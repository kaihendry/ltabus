package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/apex/gateway/v2"
	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
)

//go:embed static
var static embed.FS

// NextBus describes when the bus is coming
type NextBus struct {
	EstimatedArrival string `json:"EstimatedArrival"`
	Load             string `json:"Load"`
}

// Service is one bus route calling at a stop
type Service struct {
	ServiceNo string  `json:"ServiceNo"`
	NextBus   NextBus `json:"NextBus"`
	NextBus2  NextBus `json:"NextBus2"`
	NextBus3  NextBus `json:"NextBus3"`
}

// SGBusArrivals describes the response from the datamall API
type SGBusArrivals struct {
	BusStopCode string    `json:"BusStopCode"`
	Services    []Service `json:"Services"`
}

// A fictional bus stop that always has buses coming. It never reaches
// datamall, so the render can be checked - by hand, by the tests, or by the
// deploy - without depending on LTA being up or on an ACCOUNTKEY. It is
// marked noindex and named as a test stop so nobody mistakes it for live data.
const (
	testStopCode = "99999"
	testStopName = "Test Bus Stop"
)

// testArrivals makes up buses relative to now, so the stop always looks live.
// Every offset carries a half minute: on a whole minute the countdown would
// already read one lower by the time the page renders.
func testArrivals(now time.Time) (arrivals SGBusArrivals) {
	sgt := now.In(time.FixedZone("SGT", 8*60*60))
	at := func(d time.Duration) string { return sgt.Add(d).Format(time.RFC3339) }

	arrivals.BusStopCode = testStopCode
	// deliberately not in arrival order, so the sort has something to do
	arrivals.Services = []Service{
		{
			ServiceNo: "666",
			NextBus:   NextBus{EstimatedArrival: at(5*time.Minute + 30*time.Second), Load: "SDA"},
			NextBus2:  NextBus{EstimatedArrival: at(17*time.Minute + 30*time.Second), Load: "LSD"},
			NextBus3:  NextBus{EstimatedArrival: at(32*time.Minute + 30*time.Second), Load: "SEA"},
		},
		{
			ServiceNo: "42",
			NextBus:   NextBus{EstimatedArrival: at(time.Minute + 30*time.Second), Load: "SEA"},
		},
	}
	sortByArrival(arrivals.Services)
	return
}

const datamallURL = "https://datamall2.mytransport.sg/ltaodataservice/v3/BusArrival"

type Server struct {
	mux         *http.ServeMux
	busStops    BusStops
	stopNames   map[string]string
	index       *template.Template
	client      *http.Client
	datamallURL string
	accountKey  string
	version     string
	// now is the clock, swapped out in tests
	now func() time.Time
}

type responseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	bytes       int
}

func (rw *responseWriter) WriteHeader(code int) {
	if !rw.wroteHeader {
		rw.status = code
		rw.wroteHeader = true
		rw.ResponseWriter.WriteHeader(code)
	}
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	if !rw.wroteHeader {
		rw.WriteHeader(http.StatusOK)
	}
	n, err := rw.ResponseWriter.Write(b)
	rw.bytes += n
	return n, err
}

func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

func getLogger(logLevel string) *slog.Logger {
	var level slog.Level
	if logLevel != "" {
		if err := level.UnmarshalText([]byte(logLevel)); err != nil {
			panic(fmt.Sprintf("Invalid log level %s: %v", logLevel, err))
		}
	}
	opts := &slog.HandlerOptions{Level: level}
	if _, ok := os.LookupEnv("AWS_LAMBDA_FUNCTION_NAME"); ok {
		return slog.New(slog.NewJSONHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, opts))
}

func main() {
	slog.SetDefault(getLogger(os.Getenv("LOGLEVEL")))

	server, err := NewServer("static/all.json")
	if err != nil {
		slog.Error("failed to create server", "error", err)
		os.Exit(1)
	}

	handler := server.middlewareChain(server.mux)

	if _, ok := os.LookupEnv("AWS_LAMBDA_FUNCTION_NAME"); ok {
		slog.Info("starting server", "version", server.version)
		lambda.Start(lambdaHandler(handler))
		return
	}

	slog.Info("starting local server", "version", server.version, "port", os.Getenv("PORT"))
	if err = http.ListenAndServe(net.JoinHostPort(os.Getenv("LTABUS_LISTEN_HOST"), os.Getenv("PORT")), handler); err != nil {
		slog.Error("error listening", "error", err)
	}
}

func NewServer(busStopsPath string) (*Server, error) {
	bs, err := loadBusJSON(busStopsPath)
	if err != nil {
		return nil, fmt.Errorf("load bus stops: %w", err)
	}
	if len(bs) == 0 {
		return nil, fmt.Errorf("bus stop data is empty")
	}

	stopNames := make(map[string]string, len(bs)+1)
	for _, stop := range bs {
		stopNames[stop.BusStopCode] = stop.Description
	}
	stopNames[testStopCode] = testStopName

	srv := Server{
		mux:         http.NewServeMux(),
		busStops:    bs,
		stopNames:   stopNames,
		client:      &http.Client{Timeout: 2 * time.Second},
		datamallURL: datamallURL,
		accountKey:  os.Getenv("ACCOUNTKEY"),
		version:     os.Getenv("VERSION"),
		now:         time.Now,
	}
	funcs := template.FuncMap{
		"version":      func() string { return srv.version },
		"totalStops":   func() int { return len(srv.busStops) },
		"nameBusStop":  srv.nameBusStop,
		"isTestStop":   func(id string) bool { return id == testStopCode },
		"styleBusStop": styleBusStop,
		"loadClass":    loadClass,
		"countdown":    formatCountdown,
	}
	srv.index, err = template.New("").Funcs(funcs).ParseFS(static, "static/index.html")
	if err != nil {
		return nil, fmt.Errorf("parse index template: %w", err)
	}

	srv.routes()

	return &srv, nil
}

func (s *Server) routes() {
	s.mux.Handle("GET /{$}", setVisitorCookie(http.HandlerFunc(s.handleIndex)))
	s.mux.HandleFunc("GET /closest", s.handleClosest)
	s.mux.HandleFunc("GET /icon", handleIcon)

	fileServer := http.FileServer(http.FS(static))
	s.mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		fileServer.ServeHTTP(w, r)
	}))
}

func (s *Server) middlewareChain(handler http.Handler) http.Handler {
	return logRequest(recoverPanic(handler))
}

func recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := recover(); err != nil {
				slog.Error("recovered from panic", "error", err)
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleClosest(w http.ResponseWriter, r *http.Request) {
	lat, err := strconv.ParseFloat(r.URL.Query().Get("lat"), 64)
	if err != nil || math.IsNaN(lat) || math.IsInf(lat, 0) || lat < -90 || lat > 90 {
		http.Error(w, "invalid latitude", http.StatusBadRequest)
		return
	}

	lng, err := strconv.ParseFloat(r.URL.Query().Get("lng"), 64)
	if err != nil || math.IsNaN(lng) || math.IsInf(lng, 0) || lng < -180 || lng > 180 {
		http.Error(w, "invalid longitude", http.StatusBadRequest)
		return
	}

	closest := s.busStops.closest(Point{lat: lat, lng: lng})
	http.Redirect(w, r, fmt.Sprintf("/?id=%s", closest.BusStopCode), http.StatusFound)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	id := r.URL.Query().Get("id")
	var arriving SGBusArrivals

	if id == testStopCode {
		arriving = testArrivals(now)
	} else if id != "" {
		var err error
		arriving, err = s.busArrivals(r.Context(), id)
		if err != nil {
			slog.Warn("failed to retrieve bus timings", "error", err)
			http.Error(w, fmt.Sprintf("datamall API is returning, %s", err.Error()), http.StatusFailedDependency)
			return
		}
	}

	data := struct {
		SGBusArrivals
		Now time.Time
	}{arriving, now}
	var buf bytes.Buffer
	if err := s.index.ExecuteTemplate(&buf, "index.html", data); err != nil {
		slog.Error("template failed to render", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	w.Header().Set("X-Version", s.version)
	_, _ = w.Write(buf.Bytes())
}

// Match app.js: truncate toward zero, using seconds through +/-60 seconds.
func formatCountdown(arrival string, now time.Time) string {
	at, err := time.Parse(time.RFC3339, arrival)
	if err != nil {
		return arrival
	}
	seconds := at.Sub(now).Seconds()
	if math.Abs(seconds) > 60 {
		return fmt.Sprintf("%dm", int(seconds/60))
	}
	return fmt.Sprintf("%ds", int(seconds))
}

type ltaTimingKey struct{}

type ltaTiming struct {
	attempted       bool
	headers, lookup time.Duration
	status          int
}

func (s *Server) busArrivals(ctx context.Context, stopID string) (SGBusArrivals, error) {
	if stopID == "" {
		return SGBusArrivals{}, fmt.Errorf("invalid stop ID")
	}

	endpoint := s.datamallURL + "?BusStopCode=" + url.QueryEscape(stopID)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return SGBusArrivals{}, err
	}

	req.Header.Set("AccountKey", s.accountKey)

	timing, _ := ctx.Value(ltaTimingKey{}).(*ltaTiming)
	start := time.Now()
	if timing != nil {
		timing.attempted = true
		// The decoder streams the body, so lookup includes decoding and sorting.
		defer func() { timing.lookup = time.Since(start) }()
	}
	res, err := s.client.Do(req)
	if timing != nil && res != nil {
		timing.headers = time.Since(start)
		timing.status = res.StatusCode
	}
	if err != nil {
		return SGBusArrivals{}, err
	}
	defer func() {
		if err := res.Body.Close(); err != nil {
			slog.Error("failed to close response body", "error", err)
		}
	}()

	if res.StatusCode != http.StatusOK {
		return SGBusArrivals{}, fmt.Errorf("bad response: %d", res.StatusCode)
	}

	return parseArrivals(res.Body)
}

// parseArrivals decodes a datamall response, soonest bus first
func parseArrivals(r io.Reader) (SGBusArrivals, error) {
	var arrivals SGBusArrivals
	if err := json.NewDecoder(r).Decode(&arrivals); err != nil {
		return SGBusArrivals{}, fmt.Errorf("decode response: %w", err)
	}

	sortByArrival(arrivals.Services)

	return arrivals, nil
}

// sortByArrival puts the buses arriving soonest first, with missing arrivals last.
func sortByArrival(services []Service) {
	slices.SortFunc(services, func(a, b Service) int {
		ea, eb := a.NextBus.EstimatedArrival, b.NextBus.EstimatedArrival
		if ea == eb {
			return 0
		}
		if ea == "" {
			return 1
		}
		if eb == "" {
			return -1
		}
		return cmp.Compare(ea, eb)
	})
}

type Point struct {
	lat float64
	lng float64
}

// BusStop describes a Singaporean (LTA) bus stop
type BusStop struct {
	BusStopCode string  `json:"BusStopCode"`
	RoadName    string  `json:"RoadName"`
	Description string  `json:"Description"`
	Latitude    float64 `json:"Latitude"`
	Longitude   float64 `json:"Longitude"`
}

type BusStops []BusStop

func loadBusJSON(jsonfile string) (BusStops, error) {
	content, err := static.ReadFile(jsonfile)
	if err != nil {
		return nil, err
	}
	var bs BusStops
	if err := json.Unmarshal(content, &bs); err != nil {
		return nil, err
	}
	return bs, nil
}

func (bs BusStops) closest(location Point) BusStop {
	if len(bs) == 0 {
		return BusStop{}
	}
	best := 0
	closestSoFar := location.distance(Point{bs[0].Latitude, bs[0].Longitude})
	for i := 1; i < len(bs); i++ {
		distance := location.distance(Point{bs[i].Latitude, bs[i].Longitude})
		if distance < closestSoFar {
			best = i
			closestSoFar = distance
		}
	}
	return bs[best]
}

func (s *Server) nameBusStop(id string) string {
	return s.stopNames[id]
}

func styleBusStop(busStopID string) template.CSS {
	c := stopColor(busStopID)
	return template.CSS(fmt.Sprintf("--stop-bg: #%02x%02x%02x; background-color: #%02x%02x%02x", c.R, c.G, c.B, c.R, c.G, c.B))
}

func loadClass(load string) string {
	switch load {
	case "SEA":
		return "load-seats"
	case "SDA":
		return "load-standing"
	case "LSD":
		return "load-full"
	default:
		return ""
	}
}

func (p Point) distance(p2 Point) float64 {
	latd := p2.lat - p.lat
	lngd := p2.lng - p.lng
	return latd*latd + lngd*lngd
}

func logRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var timing ltaTiming
		r = r.WithContext(context.WithValue(r.Context(), ltaTimingKey{}, &timing))
		rw := &responseWriter{
			ResponseWriter: w,
			status:         http.StatusOK,
		}

		defer func() {
			logger := slog.Default()
			if logger.Enabled(r.Context(), slog.LevelDebug) {
				for name, values := range rw.Header() {
					for _, value := range values {
						logger.DebugContext(r.Context(), "response header", "name", name, "value", value)
					}
				}
			}

			attrs := []slog.Attr{
				slog.String("req_method", r.Method),
				slog.String("req_ip", r.RemoteAddr),
				slog.String("req_path", r.RequestURI),
				slog.Int("res_status", rw.status),
				slog.Int("res_size", rw.bytes),
				slog.String("res_content_type", rw.Header().Get("Content-Type")),
				slog.Int64("duration", time.Since(start).Milliseconds()),
			}
			if timing.attempted {
				attrs = append(attrs, slog.Float64("lta_lookup_ms", timing.lookup.Seconds()*1000))
				if timing.status != 0 {
					attrs = append(attrs, slog.Int("lta_status", timing.status),
						slog.Float64("lta_headers_ms", timing.headers.Seconds()*1000))
				}
			}
			// A visitor counts once the browser sends the cookie back, which a
			// new browser does at once for the page's stylesheet, script, icon
			// and manifest. Clients that never do (bots, cookie-blocking
			// kiosks) have no unique field, so visitors.sh leaves them out.
			if visitor, err := r.Cookie("visitor"); err == nil && visitor.Value != "" {
				attrs = append(attrs, slog.String("unique", visitor.Value))
			}
			logger.LogAttrs(r.Context(), slog.LevelInfo, "response", attrs...)
		}()
		next.ServeHTTP(rw, r)
	})
}

// setVisitorCookie gives a page visitor without a cookie a new random ID. It is
// not logged here, so a client that drops cookies is not a new visitor on
// every request; logRequest counts the ID when the browser sends it back.
func setVisitorCookie(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie("visitor"); err != nil || cookie.Value == "" {
			http.SetCookie(w, &http.Cookie{
				Name:    "visitor",
				Value:   "visitor-" + rand.Text(),
				Path:    "/",
				Expires: time.Now().Add(365 * 24 * time.Hour),
			})
		}
		next.ServeHTTP(w, r)
	})
}

// lambdaHandler keeps cookies only in the HTTP API v2 cookies field. The
// gateway also copies them into Headers at WriteHeader time, duplicating them.
func lambdaHandler(handler http.Handler) func(context.Context, events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	return func(ctx context.Context, event events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
		r, err := gateway.NewRequest(ctx, event)
		if err != nil {
			return events.APIGatewayV2HTTPResponse{}, err
		}
		w := gateway.NewResponse()
		handler.ServeHTTP(w, r)
		response := w.End()
		for key := range response.Headers {
			if strings.EqualFold(key, "Set-Cookie") {
				delete(response.Headers, key)
			}
		}
		for key := range response.MultiValueHeaders {
			if strings.EqualFold(key, "Set-Cookie") {
				delete(response.MultiValueHeaders, key)
			}
		}
		return response, nil
	}
}

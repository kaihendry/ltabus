package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image/color"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
)

func TestRoutesAndVisitorCookies(t *testing.T) {
	server, err := NewServer("static/all.json")
	if err != nil {
		t.Fatal(err)
	}
	handler := server.middlewareChain(server.mux)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(old)
	for _, tc := range []struct {
		path   string
		status int
		page   bool
	}{
		{"/", 200, true}, {"/?id=99999", 200, true},
		{"/nonsense", 404, false}, {"/robots.txt", 404, false},
		{"/static/app.css", 200, false}, {"/icon?stop=99999", 200, false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			logs.Reset()
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
			want := 0
			if tc.page {
				want = 1
			}
			if cookies := w.Result().Cookies(); len(cookies) != want {
				t.Fatalf("cookies = %v, want %d", cookies, want)
			}
			if strings.Contains(logs.String(), `"unique"`) {
				t.Fatalf("cookieless request counted as a visitor: %s", logs.String())
			}
			// Any request that sends the cookie back counts, so a first visit
			// is confirmed by the page's own stylesheet, script or icon.
			logs.Reset()
			r := httptest.NewRequest("GET", tc.path, nil)
			r.AddCookie(&http.Cookie{Name: "visitor", Value: "visitor-existing"})
			w = httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if len(w.Result().Cookies()) != 0 {
				t.Fatal("returning visitor cookie replaced")
			}
			if !strings.Contains(logs.String(), `"msg":"response"`) || !strings.Contains(logs.String(), `"unique":"visitor-existing"`) {
				t.Fatalf("returned cookie not counted: %s", logs.String())
			}
		})
	}
}

func TestLambdaCookies(t *testing.T) {
	for _, count := range []int{1, 2} {
		handler := lambdaHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: "visitor", Value: "existing"})
			if count == 2 {
				http.SetCookie(w, &http.Cookie{Name: "second", Value: "value"})
			}
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte{0, 1, 2})
		}))
		response, err := handler(context.Background(), events.APIGatewayV2HTTPRequest{
			RawPath: "/", RequestContext: events.APIGatewayV2HTTPRequestContext{
				HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: "GET", Path: "/"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		payload, err := json.Marshal(response)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(payload)), "set-cookie") {
			t.Fatalf("duplicate cookie headers: %s", payload)
		}
		if len(response.Cookies) != count || response.Cookies[0] != "visitor=existing" {
			t.Fatalf("cookies = %v", response.Cookies)
		}
		if response.StatusCode != 201 || !response.IsBase64Encoded || response.Body != "AAEC" || response.Headers["Content-Type"] != "image/png" {
			t.Fatalf("response changed: %s", payload)
		}
	}
}

func TestHandleClosest(t *testing.T) {
	server, err := NewServer("static/all.json")
	if err != nil {
		t.Fatal(err)
	}
	handler := server.middlewareChain(server.mux)

	for _, tc := range []struct {
		query  string
		status int
	}{
		{"lat=1.3&lng=103.85", http.StatusFound},
		{"lat=NaN&lng=103.85", http.StatusBadRequest},
		{"lat=1.3&lng=NaN", http.StatusBadRequest},
		{"lat=Inf&lng=103.85", http.StatusBadRequest},
		{"lat=-Inf&lng=103.85", http.StatusBadRequest},
		{"lat=91&lng=103.85", http.StatusBadRequest},
		{"lat=1.3&lng=181", http.StatusBadRequest},
		{"lat=abc&lng=103.85", http.StatusBadRequest},
		{"", http.StatusBadRequest},
	} {
		t.Run(tc.query, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/closest?"+tc.query, nil))
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
			if tc.status == http.StatusFound {
				if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/?id=") {
					t.Fatalf("Location = %q, want /?id=...", loc)
				}
			}
		})
	}
}

func TestHandleIcon(t *testing.T) {
	for _, tc := range []struct {
		query  string
		status int
	}{
		{"stop=99999", http.StatusOK},
		{"stop=01019", http.StatusOK},
		{"", http.StatusBadRequest},
		{"stop=1234", http.StatusBadRequest},
		{"stop=123456", http.StatusBadRequest},
		{"stop=abc12345", http.StatusBadRequest},
		{"stop=12345abc", http.StatusBadRequest},
	} {
		t.Run(tc.query, func(t *testing.T) {
			w := httptest.NewRecorder()
			handleIcon(w, httptest.NewRequest(http.MethodGet, "/icon?"+tc.query, nil))
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
			if tc.status == http.StatusOK {
				img, err := png.Decode(bytes.NewReader(w.Body.Bytes()))
				if err != nil {
					t.Fatalf("decode png: %v", err)
				}
				if got := img.Bounds().Size(); got.X != 200 || got.Y != 200 {
					t.Fatalf("size = %v, want 200x200", got)
				}
				stop := strings.TrimPrefix(tc.query, "stop=")
				bg := stopColor(stop)
				if got := img.At(0, 0); got != bg {
					t.Fatalf("corner color = %v, want %v", got, bg)
				}
				var hasWhite, hasOutline bool
				minX, minY, maxX, maxY := 200, 200, 0, 0
				outline := color.RGBA{R: 31, G: 31, B: 31, A: 255}
				white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
				for y := range 200 {
					for x := range 200 {
						c := img.At(x, y)
						if c != bg {
							minX, minY = min(minX, x), min(minY, y)
							maxX, maxY = max(maxX, x), max(maxY, y)
						}
						if c == white {
							hasWhite = true
						}
						if c == outline {
							hasOutline = true
						}
					}
				}
				if !hasWhite || !hasOutline {
					t.Fatalf("icon missing text or outline: white=%v outline=%v", hasWhite, hasOutline)
				}
				cx, cy := (minX+maxX)/2, (minY+maxY)/2
				if cx < 95 || cx > 105 || cy < 95 || cy > 105 {
					t.Fatalf("text center = (%d,%d), want near (100,100)", cx, cy)
				}
			}
		})
	}

	if got, want := string(styleBusStop("99999")), "--stop-bg: #d3eb9a; background-color: #d3eb9a"; got != want {
		t.Fatalf("styleBusStop(99999) = %q, want %q", got, want)
	}
}

func TestBusArrivals(t *testing.T) {
	var gotCode, gotKey string
	var status int
	var body string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCode = r.URL.Query().Get("BusStopCode")
		gotKey = r.Header.Get("AccountKey")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer upstream.Close()

	server, err := NewServer("static/all.json")
	if err != nil {
		t.Fatal(err)
	}
	server.datamallURL = upstream.URL
	server.accountKey = "secret-key"
	server.client = upstream.Client()

	status = http.StatusOK
	body = `{"BusStopCode":"01019","Services":[{"ServiceNo":"12","NextBus":{"EstimatedArrival":"2026-08-24T21:05:00+08:00","Load":"SEA"}}]}`
	got, err := server.busArrivals(context.Background(), "01019&foo=bar")
	if err != nil {
		t.Fatalf("busArrivals: %v", err)
	}
	if gotCode != "01019&foo=bar" {
		t.Fatalf("BusStopCode = %q, want escaped query value", gotCode)
	}
	if gotKey != "secret-key" {
		t.Fatalf("AccountKey = %q, want secret-key", gotKey)
	}
	if len(got.Services) != 1 || got.Services[0].ServiceNo != "12" {
		t.Fatalf("services = %+v", got.Services)
	}

	// Upstream decode failures should return 424 and log WARN, not ERROR.
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(old)

	handler := server.middlewareChain(server.mux)
	for _, id := range []string{"01019", "99999", ""} {
		logs.Reset()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/?id="+id, nil))
		var entry map[string]any
		if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
			t.Fatal(err)
		}
		if id == "01019" {
			if entry["lta_status"] != float64(200) || entry["lta_lookup_ms"].(float64) < entry["lta_headers_ms"].(float64) {
				t.Fatalf("invalid timings: %v", entry)
			}
		} else if entry["lta_lookup_ms"] != nil {
			t.Fatalf("unexpected LTA timing: %v", entry)
		}
	}
	logs.Reset()
	body = "{not json"
	w := httptest.NewRecorder()
	server.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?id=01019", nil))
	if w.Code != http.StatusFailedDependency {
		t.Fatalf("status = %d, want 424", w.Code)
	}
	if strings.Contains(logs.String(), `"level":"ERROR"`) {
		t.Fatalf("upstream decode failure logged at ERROR: %s", logs.String())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := server.busArrivals(ctx, "01019"); err == nil {
		t.Fatal("expected error for canceled context")
	}
}

func TestMethodRouting(t *testing.T) {
	server, err := NewServer("static/all.json")
	if err != nil {
		t.Fatal(err)
	}
	handler := server.middlewareChain(server.mux)

	for _, tc := range []struct {
		method string
		path   string
		status int
	}{
		{http.MethodHead, "/", http.StatusOK},
		{http.MethodPost, "/", http.StatusMethodNotAllowed},
		{http.MethodPost, "/closest?lat=1.3&lng=103.85", http.StatusMethodNotAllowed},
		{http.MethodPost, "/icon?stop=99999", http.StatusMethodNotAllowed},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
		})
	}
}

func TestSortByArrival(t *testing.T) {
	services := []Service{
		{ServiceNo: "missing"},
		{ServiceNo: "later", NextBus: NextBus{EstimatedArrival: "2026-08-24T21:10:00+08:00"}},
		{ServiceNo: "sooner", NextBus: NextBus{EstimatedArrival: "2026-08-24T21:02:00+08:00"}},
		{ServiceNo: "missing2"},
	}
	sortByArrival(services)

	want := []string{"sooner", "later", "missing", "missing2"}
	for i, w := range want {
		if services[i].ServiceNo != w {
			t.Fatalf("services[%d] = %q, want %q (all: %+v)", i, services[i].ServiceNo, w, services)
		}
	}
}

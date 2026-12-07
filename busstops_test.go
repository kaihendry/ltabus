package main

import "testing"

func TestNewServerRejectsBadStops(t *testing.T) {
	for _, path := range []string{"static/missing.json", "static/index.html"} {
		t.Run(path, func(t *testing.T) {
			server, err := NewServer(path)
			if err == nil || server != nil {
				t.Fatalf("NewServer(%q) = %v, %v; want nil server and an error", path, server, err)
			}
		})
	}
}

func Benchmark_closest(b *testing.B) {
	bs, err := loadBusJSON("static/all.json")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		bs.closest(Point{})
	}
}

func TestBusStops_closest(t *testing.T) {
	t.Parallel()
	// Keep coordinates fixed: the live dataset is updated weekly.
	bs := BusStops{
		{BusStopCode: "farther", Latitude: 2, Longitude: 104},
		{
			BusStopCode: "25059",
			RoadName:    "Tuas Sth Way",
			Description: "Aft Tuas Sth Blvd",
			Latitude:    1.270007,
			Longitude:   103.61725,
		},
		{BusStopCode: "farthest", Latitude: 3, Longitude: 105},
	}
	tests := []struct {
		name     string
		busStops BusStops
		location Point
		want     BusStop
	}{
		{
			name:     "Middle Earth",
			busStops: bs,
			location: Point{lat: 0.0, lng: 0.0},
			want: BusStop{
				BusStopCode: "25059",
				RoadName:    "Tuas Sth Way",
				Description: "Aft Tuas Sth Blvd",
				Latitude:    1.270007,
				Longitude:   103.61725,
			},
		},
		{
			name:     "empty",
			busStops: BusStops{},
			location: Point{lat: 1.3, lng: 103.8},
			want:     BusStop{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.busStops.closest(tt.location); got != tt.want {
				t.Errorf("BusStops.closest() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestServer_nameBusStop(t *testing.T) {
	t.Parallel()
	server, err := NewServer("static/all.json")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name            string
		busid           string
		wantDescription string
	}{
		{name: "Bras Basah", busid: "01019", wantDescription: "Bras Basah Cplx"},
		{name: "test stop", busid: testStopCode, wantDescription: testStopName},
		{name: "unknown", busid: "00000", wantDescription: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := server.nameBusStop(tt.busid); got != tt.wantDescription {
				t.Errorf("Server.nameBusStop(%q) = %q, want %q", tt.busid, got, tt.wantDescription)
			}
		})
	}
}

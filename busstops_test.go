package main

import (
	"reflect"
	"testing"
)

// We need to ensure compiler actually returns the value
// A clever compiler might optimise it out, rendering our
// benchmarking results incorrect

var stop BusStop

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
	bs, _ := loadBusJSON("static/all.json")
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		stop = bs.closest(Point{}) // ensure the compiler returns a value
	}
}

func TestBusStops_closest(t *testing.T) {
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
	type args struct {
		location Point
	}
	tests := []struct {
		name     string
		BusStops BusStops
		args     args
		wantB    BusStop
	}{
		{
			name:     "Middle Earth",
			BusStops: bs,
			args: args{
				location: Point{
					lat: 0.0,
					lng: 0.0,
				},
			},
			wantB: BusStop{
				BusStopCode: "25059",
				RoadName:    "Tuas Sth Way",
				Description: "Aft Tuas Sth Blvd",
				Latitude:    1.270007,
				Longitude:   103.61725,
			},
		},
	}
	for _, tt := range tests {
		t.Parallel()
		t.Run(tt.name, func(t *testing.T) {
			if gotB := tt.BusStops.closest(tt.args.location); !reflect.DeepEqual(gotB, tt.wantB) {
				t.Errorf("BusStops.closest() = %+v, want %+v", gotB, tt.wantB)
			}
		})
	}
	if got := (BusStops{}).closest(Point{lat: 1.3, lng: 103.8}); got != (BusStop{}) {
		t.Errorf("empty BusStops.closest() = %+v, want zero BusStop", got)
	}
}

func TestBusStops_nameBusStopID(t *testing.T) {
	bs, _ := loadBusJSON("static/all.json")
	type args struct {
		busid string
	}
	tests := []struct {
		name            string
		BusStops        BusStops
		args            args
		wantDescription string
	}{
		{
			name:     "Bras Basah",
			BusStops: bs,
			args: args{
				busid: "01019",
			},
			wantDescription: "Bras Basah Cplx",
		},
	}
	for _, tt := range tests {
		t.Parallel()
		t.Run(tt.name, func(t *testing.T) {
			if gotDescription := tt.BusStops.nameBusStop(tt.args.busid); gotDescription != tt.wantDescription {
				t.Errorf("BusStops.nameBusStopID() = %v, want %v", gotDescription, tt.wantDescription)
			}
		})
	}
}

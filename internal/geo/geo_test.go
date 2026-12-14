package geo

import (
	"math"
	"testing"
)

func TestDistance(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		a, b     Point
		want     float64
		tolerane float64
	}{
		{"same point", Point{-6.2, 106.8}, Point{-6.2, 106.8}, 0, 0.001},
		// Monas (Jakarta) -> Bundaran HI, ~2.4 km.
		{"monas to bundaran HI", Point{-6.175392, 106.827153}, Point{-6.195000, 106.823000}, 2228, 30},
		// 0.001 deg latitude ~ 111 m everywhere.
		{"0.001 deg latitude", Point{-6.2, 106.8}, Point{-6.201, 106.8}, 111.2, 0.5},
		// London -> Paris ~ 343.5 km.
		{"london to paris", Point{51.5074, -0.1278}, Point{48.8566, 2.3522}, 343_560, 500},
		{"antipodes", Point{0, 0.0001}, Point{0, 180}, math.Pi * EarthRadiusMeters, 50},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Distance(tc.a, tc.b)
			if math.Abs(got-tc.want) > tc.tolerane {
				t.Fatalf("Distance = %.2f, want %.2f ± %.2f", got, tc.want, tc.tolerane)
			}
			if back := Distance(tc.b, tc.a); math.Abs(back-got) > 1e-6 {
				t.Fatalf("distance not symmetric: %f vs %f", got, back)
			}
		})
	}
}

func TestNearest(t *testing.T) {
	t.Parallel()
	office := Fence{ID: "office", Center: Point{-6.2, 106.8}, RadiusMeters: 100}
	branch := Fence{ID: "branch", Center: Point{-6.21, 106.8}, RadiusMeters: 2000}
	tests := []struct {
		name    string
		p       Point
		fences  []Fence
		wantID  string
		inRange bool
	}{
		{"no fences", Point{-6.2, 106.8}, nil, "", false},
		{"inside office", Point{-6.2005, 106.8}, []Fence{office}, "office", true},
		{"just outside office (~111m)", Point{-6.201, 106.8}, []Fence{office}, "office", false},
		{"edge exactly on radius counts as in", Point{-6.2, 106.8}, []Fence{{ID: "zero", Center: Point{-6.2, 106.8}, RadiusMeters: 0}}, "zero", true},
		// Closer to office center but outside its 100m radius; inside the big branch fence.
		{"prefers a fence that contains the point", Point{-6.2015, 106.8}, []Fence{office, branch}, "branch", true},
		{"far from all returns the nearest fence", Point{-7.0, 110.0}, []Fence{office, branch}, "branch", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := Nearest(tc.p, tc.fences)
			if m.FenceID != tc.wantID || m.InRange != tc.inRange {
				t.Fatalf("Nearest = %+v, want id=%q inRange=%v", m, tc.wantID, tc.inRange)
			}
		})
	}
}

func TestPointValid(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		p    Point
		want bool
	}{
		{Point{-6.2, 106.8}, true},
		{Point{0, 0}, false},
		{Point{91, 0}, false},
		{Point{0, -181}, false},
		{Point{math.NaN(), 1}, false},
	} {
		if got := tc.p.Valid(); got != tc.want {
			t.Errorf("%+v.Valid() = %v, want %v", tc.p, got, tc.want)
		}
	}
}

// Package geo holds the server-side geofence math. Client-reported "in range" flags are never
// trusted; the server always recomputes the distance from the raw coordinates.
package geo

import "math"

// EarthRadiusMeters is the mean Earth radius used by the Haversine formula.
const EarthRadiusMeters = 6371008.8

// Point is a WGS84 coordinate in decimal degrees.
type Point struct {
	Lat float64
	Lng float64
}

// Valid reports whether p is a real coordinate (and not the 0,0 "null island" GPS default).
func (p Point) Valid() bool {
	if math.IsNaN(p.Lat) || math.IsNaN(p.Lng) {
		return false
	}
	if p.Lat < -90 || p.Lat > 90 || p.Lng < -180 || p.Lng > 180 {
		return false
	}
	return p.Lat != 0 || p.Lng != 0
}

// Distance returns the great-circle distance between a and b in meters (Haversine).
func Distance(a, b Point) float64 {
	rad := math.Pi / 180
	dLat := (b.Lat - a.Lat) * rad
	dLng := (b.Lng - a.Lng) * rad
	s := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * EarthRadiusMeters * math.Asin(math.Min(1, math.Sqrt(s)))
}

// Fence is a circular geofence.
type Fence struct {
	ID           string
	Center       Point
	RadiusMeters float64
}

// Match is the result of checking a point against a set of fences.
type Match struct {
	FenceID        string  // nearest fence ("" when there are no fences)
	DistanceMeters float64 // distance to the nearest fence's center
	InRange        bool    // inside at least one fence
}

// Nearest checks p against fences. If p is inside one or more fences, the closest of those is
// returned with InRange=true; otherwise the closest fence overall with InRange=false.
func Nearest(p Point, fences []Fence) Match {
	best := Match{DistanceMeters: math.Inf(1)}
	bestInside := Match{DistanceMeters: math.Inf(1)}
	for _, f := range fences {
		d := Distance(p, f.Center)
		if d < best.DistanceMeters {
			best = Match{FenceID: f.ID, DistanceMeters: d}
		}
		if d <= f.RadiusMeters && d < bestInside.DistanceMeters {
			bestInside = Match{FenceID: f.ID, DistanceMeters: d, InRange: true}
		}
	}
	if bestInside.InRange {
		return bestInside
	}
	if best.FenceID == "" {
		return Match{}
	}
	return best
}

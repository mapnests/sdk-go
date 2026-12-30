package sdk

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strconv"
)

const (
	defaultPolylinePrecision = 6
	earthRadiusMeters        = 6371008.8
	RDPToleranceMeters       = 2.0
)

type RideType string

const (
	RideTypeInnerCity = RideType("inner_city") // default
	RideTypeInterCity = RideType("inter_city")
)

var (
	ErrEmptyPolyline     = errors.New("polyline is required")
	ErrInvalidPolyline   = errors.New("invalid polyline encoding")
	ErrInvalidPrecision  = errors.New("only precision 5 or 6 is allowed")
	ErrNoMatchedPolyline = errors.New("route match returned no polyline")
	ErrInvalidRideType   = errors.New(`ride type must be either "inner_city" or "inter_city"`)
)

type StaticMapRequest struct {
	Polyline  string
	Precision string
	Mode      Mode
	RideType  RideType
	Markers   []Coordinate
}

type StaticMapResponse struct {
	ImageBase64            string
	PolylineDistanceMeters float64
	Matchings              []PolylineMatching
}

// staticMapBody is the request body of the static map API.
type staticMapBody struct {
	Polyline  string       `json:"polyline"`
	Precision string       `json:"precision"`
	Markers   []Coordinate `json:"markers"`
}

func (s *client) StaticMap(ctx context.Context, request StaticMapRequest) (*StaticMapResponse, error) {
	if request.Polyline == "" {
		return nil, ErrEmptyPolyline
	}
	for _, m := range request.Markers {
		if err := ValidateLatLon(m.Lat, m.Lon); err != nil {
			return nil, err
		}
	}

	switch request.RideType {
	case "", RideTypeInnerCity, RideTypeInterCity:
	default:
		return nil, fmt.Errorf("%w: got %q", ErrInvalidRideType, request.RideType)
	}

	precision := defaultPolylinePrecision
	if request.Precision != "" {
		p, err := strconv.Atoi(request.Precision)
		if err != nil || (p != 5 && p != 6) {
			return nil, fmt.Errorf("%w: got %q", ErrInvalidPrecision, request.Precision)
		}
		precision = p
	}

	rawPoints, err := DecodePolyline(request.Polyline, precision)
	if err != nil {
		return nil, err
	}
	// A wrong precision scales every coordinate by 10, which puts it out of bounds.
	for i, p := range rawPoints {
		if err := ValidateLatLon(p.Lat, p.Lon); err != nil {
			return nil, fmt.Errorf("polyline point %d (decoded with precision %d, check Precision): %w", i, precision, err)
		}
	}
	rawDistance := pointsDistance(rawPoints)

	// Inter city draws the raw polyline; inner city draws the road matched one.
	points := rawPoints
	var matchings []PolylineMatching
	if request.RideType != RideTypeInterCity {
		match, err := s.MatchPolyline(ctx, MatchPolylineRequest{Polyline: request.Polyline, Mode: request.Mode})
		if err != nil {
			return nil, err
		}
		if points, err = matchedPoints(match); err != nil {
			return nil, err
		}
		matchings = match.Data.Matchings
	}

	// The static map API is given precision 5.
	precision = 5
	points = roundPoints(points, precision)

	// The API expects the simplified polyline base64-encoded.
	image, err := s.request("staticMap", staticMapBody{
		Polyline:  base64.StdEncoding.EncodeToString(encodePolyline(simplifyPolyline(points, RDPToleranceMeters), precision)),
		Precision: strconv.Itoa(precision),
		Markers:   request.Markers,
	})
	if err != nil {
		return nil, err
	}

	return &StaticMapResponse{
		ImageBase64:            base64.StdEncoding.EncodeToString(image),
		PolylineDistanceMeters: rawDistance,
		Matchings:              matchings,
	}, nil
}

// matchedPoints decodes all matchings into one path, in order. The match API
// returns precision 6 polylines.
func matchedPoints(match *MatchPolylineResponse) ([]Coordinate, error) {
	var points []Coordinate
	for _, m := range match.Data.Matchings {
		decoded, err := DecodePolyline(m.Polyline, defaultPolylinePrecision)
		if err != nil {
			return nil, fmt.Errorf("matched polyline: %w", err)
		}
		for _, p := range decoded {
			if err := ValidateLatLon(p.Lat, p.Lon); err != nil {
				return nil, fmt.Errorf("matched polyline: %w", err)
			}
		}
		points = append(points, decoded...)
	}
	if len(points) == 0 {
		return nil, fmt.Errorf("%w: %q", ErrNoMatchedPolyline, match.Message)
	}
	return points, nil
}

// PolylineDistance returns the length of an encoded polyline in meters.
// precision must match the one used to encode it, otherwise the result is wrong.
func PolylineDistance(polyline string, precision int) (float64, error) {
	points, err := DecodePolyline(polyline, precision)
	if err != nil {
		return 0, err
	}

	return pointsDistance(points), nil
}

func pointsDistance(points []Coordinate) float64 {
	var total float64
	for i := 1; i < len(points); i++ {
		total += haversineMeters(points[i-1], points[i])
	}
	return total
}

func DecodePolyline(polyline string, precision int) ([]Coordinate, error) {
	factor := math.Pow10(precision)
	points := make([]Coordinate, 0, len(polyline)/4)
	var lat, lon int64

	for i := 0; i < len(polyline); {
		dLat, next, ok := decodePolylineValue(polyline, i)
		if !ok {
			return nil, fmt.Errorf("%w at byte %d", ErrInvalidPolyline, i)
		}
		dLon, end, ok := decodePolylineValue(polyline, next)
		if !ok {
			return nil, fmt.Errorf("%w at byte %d", ErrInvalidPolyline, next)
		}
		i = end

		lat += dLat
		lon += dLon
		points = append(points, Coordinate{Lat: float64(lat) / factor, Lon: float64(lon) / factor})
	}
	return points, nil
}

func decodePolylineValue(s string, i int) (value int64, next int, ok bool) {
	var result int64
	var shift uint
	for ; i < len(s); i++ {
		c := s[i]
		if c < 63 || c > 126 || shift >= 60 {
			return 0, 0, false
		}
		b := int64(c) - 63
		result |= (b & 0x1f) << shift
		shift += 5
		if b < 0x20 {
			if result&1 != 0 {
				return ^(result >> 1), i + 1, true
			}
			return result >> 1, i + 1, true
		}
	}
	return 0, 0, false
}

func encodePolyline(points []Coordinate, precision int) []byte {
	factor := math.Pow10(precision)
	buf := make([]byte, 0, len(points)*8)
	var prevLat, prevLon int64
	for _, p := range points {
		lat, lon := int64(math.Round(p.Lat*factor)), int64(math.Round(p.Lon*factor))
		buf = appendPolylineValue(buf, lat-prevLat)
		buf = appendPolylineValue(buf, lon-prevLon)
		prevLat, prevLon = lat, lon
	}
	return buf
}

func appendPolylineValue(buf []byte, v int64) []byte {
	v <<= 1
	if v < 0 {
		v = ^v
	}
	for ; v >= 0x20; v >>= 5 {
		buf = append(buf, byte((0x20|(v&0x1f))+63))
	}
	return append(buf, byte(v+63))
}

func roundPoints(points []Coordinate, precision int) []Coordinate {
	factor := math.Pow10(precision)
	rounded := make([]Coordinate, len(points))
	for i, p := range points {
		rounded[i] = Coordinate{
			Lat: math.Round(p.Lat*factor) / factor,
			Lon: math.Round(p.Lon*factor) / factor,
		}
	}
	return rounded
}

func simplifyPolyline(points []Coordinate, toleranceMeters float64) []Coordinate {
	if len(points) < 3 {
		return points
	}
	first, last := points[0], points[len(points)-1]
	index, maxDist := 0, 0.0
	for i := 1; i < len(points)-1; i++ {
		if d := segmentDistanceMeters(points[i], first, last); d > maxDist {
			index, maxDist = i, d
		}
	}
	if maxDist <= toleranceMeters {
		return []Coordinate{first, last}
	}
	left := simplifyPolyline(points[:index+1], toleranceMeters)
	right := simplifyPolyline(points[index:], toleranceMeters)
	return append(left[:len(left):len(left)], right[1:]...)
}

func segmentDistanceMeters(p, a, b Coordinate) float64 {
	const rad = math.Pi / 180
	k := math.Cos(a.Lat*rad) * earthRadiusMeters * rad
	bx, by := (b.Lon-a.Lon)*k, (b.Lat-a.Lat)*earthRadiusMeters*rad
	px, py := (p.Lon-a.Lon)*k, (p.Lat-a.Lat)*earthRadiusMeters*rad
	l2 := bx*bx + by*by
	if l2 == 0 {
		return haversineMeters(p, a)
	}
	t := math.Max(0, math.Min(1, (px*bx+py*by)/l2))
	return math.Hypot(px-t*bx, py-t*by)
}

func haversineMeters(a, b Coordinate) float64 {
	const rad = math.Pi / 180
	dLat := (b.Lat - a.Lat) * rad
	dLon := (b.Lon - a.Lon) * rad
	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusMeters * math.Asin(math.Sqrt(h))
}

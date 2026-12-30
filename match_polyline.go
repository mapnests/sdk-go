package sdk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

type MatchPolylineRequest struct {
	Polyline    string  `json:"base64OfPolyline"`
	Mode        Mode    `json:"mode"`
	Traceparent *string `json:"Traceparent"`
}

type PolylineMatching struct {
	Polyline         string  `json:"polyline"`
	DistanceInMetres float64 `json:"distanceInMetres"`
	EtaInSeconds     float64 `json:"etaInSeconds"`
	Confidence       float64 `json:"confidence"`
}

type MatchPolylineData struct {
	Matchings []PolylineMatching `json:"matchings"`
}

type MatchPolylineResponse struct {
	Status  bool              `json:"status"`
	Message string            `json:"message"`
	Data    MatchPolylineData `json:"data"`
}

func (s *client) MatchPolyline(ctx context.Context, request MatchPolylineRequest) (*MatchPolylineResponse, error) {

	if request.Polyline == "" {
		return nil, ErrEmptyPolyline
	}

	// The API expects the polyline base64-encoded.
	request.Polyline = base64.StdEncoding.EncodeToString([]byte(request.Polyline))

	body, err := s.request("matchPolyline", request)
	if err != nil {
		return nil, err
	}

	var response MatchPolylineResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("error unmarshaling MatchPolyline response: %w", err)
	}

	return &response, nil
}

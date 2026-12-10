package presentation

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"
)

var ssoGeoClient = &http.Client{Timeout: 1500 * time.Millisecond}

// pushAttendanceGPSToSSO asynchronously forwards check-in GPS coordinates to
// https://api-id.unpak.ac.id/api/v1/identity/internal/locations/report (Redis geo-location-service).
// Fire-and-forget: non-blocking, zero DB queries, never delays or fails HRPortal attendance.
func pushAttendanceGPSToSSO(nip, nidn string, lat, lon float64, ipAddress string) {
	if lat == 0 && lon == 0 {
		return
	}
	apiToken := strings.TrimSpace(os.Getenv("SSO_GEO_API_TOKEN"))
	if apiToken == "" {
		return
	}
	apiURL := strings.TrimSpace(os.Getenv("SSO_GEO_API_URL"))
	if apiURL == "" {
		apiURL = "https://api-id.unpak.ac.id/api/v1/identity/internal/locations/report"
	}
	ident := strings.TrimSpace(nip)
	if ident == "" {
		ident = strings.TrimSpace(nidn)
	}
	if ident == "" {
		return
	}
	go func() {
		payload, err := json.Marshal(map[string]any{
			"nip":        ident,
			"latitude":   lat,
			"longitude":  lon,
			"ip_address": strings.TrimSpace(ipAddress),
			"source":     "gps_hrportal",
		})
		if err != nil {
			return
		}
		req, err := http.NewRequest(http.MethodPost, apiURL, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Token", apiToken)
		resp, err := ssoGeoClient.Do(req)
		if err == nil && resp != nil {
			_ = resp.Body.Close()
		}
	}()
}

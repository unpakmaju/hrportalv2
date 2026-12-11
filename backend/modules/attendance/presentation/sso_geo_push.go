package presentation

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"
)

var ssoGeoClient = &http.Client{Timeout: 1500 * time.Millisecond}

// extractSSOIdentityFromToken decodes the JWT payload segment (no DB/network call)
// to extract AD identity claims (preferred_username -> samaccountname, email, employeeid)
// from the Keycloak SSO token already verified by JWTMiddleware.
func extractSSOIdentityFromToken(rawToken string) (samAccountName, email, employeeID string) {
	token := strings.TrimSpace(rawToken)
	if len(token) >= 7 && strings.EqualFold(token[:7], "Bearer ") {
		token = strings.TrimSpace(token[7:])
	}
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return "", "", ""
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		decoded, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return "", "", ""
		}
	}
	var claims map[string]any
	if err := json.Unmarshal(decoded, &claims); err != nil {
		return "", "", ""
	}
	getStr := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := claims[k].(string); ok {
				if s := strings.TrimSpace(v); s != "" {
					return s
				}
			}
		}
		return ""
	}
	samAccountName = getStr("preferred_username", "samaccountname", "username")
	email = getStr("email")
	employeeID = getStr("employeeid", "employee_id")
	return samAccountName, email, employeeID
}

// pushAttendanceGPSToSSO asynchronously forwards check-in GPS coordinates to
// https://api-id.unpak.ac.id/api/v1/identity/internal/locations/report (Redis geo-location-service).
// Fire-and-forget: non-blocking, zero DB queries, never delays or fails HRPortal attendance.
func pushAttendanceGPSToSSO(authToken, nip, nidn string, lat, lon float64, ipAddress string) {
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

	sam, email, empID := extractSSOIdentityFromToken(authToken)

	ident := strings.TrimSpace(nip)
	if ident == "" {
		ident = strings.TrimSpace(nidn)
	}
	if ident == "" {
		ident = empID
	}
	if sam == "" && email == "" && ident == "" {
		return
	}

	go func() {
		body := map[string]any{
			"latitude":   lat,
			"longitude":  lon,
			"ip_address": strings.TrimSpace(ipAddress),
			"source":     "gps_hrportal",
		}
		if sam != "" {
			body["samaccountname"] = sam
		}
		if email != "" {
			body["email"] = email
		}
		if ident != "" {
			body["nip"] = ident
		}
		payload, err := json.Marshal(body)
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

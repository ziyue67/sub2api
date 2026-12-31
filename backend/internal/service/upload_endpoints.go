package service

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

type CustomEndpoint struct {
	Name        string `json:"name"`
	Endpoint    string `json:"endpoint"`
	Description string `json:"description"`
	UploadProbe bool   `json:"upload_probe,omitempty"`
	Hidden      bool   `json:"hidden,omitempty"`
}

func publicCustomEndpoints(raw string) string {
	var endpoints []CustomEndpoint
	if json.Unmarshal([]byte(raw), &endpoints) != nil {
		return "[]"
	}
	visible := make([]CustomEndpoint, 0, len(endpoints))
	for _, ep := range endpoints {
		if !ep.Hidden {
			visible = append(visible, ep)
		}
	}
	out, _ := json.Marshal(visible)
	return string(out)
}

type UploadTarget struct {
	Origin   string
	Endpoint string
	Name     string
}

// Validate at save time and again before issuing tickets. Never infer targets from the request host.
func UploadTargets(endpoints []CustomEndpoint) ([]UploadTarget, error) {
	var targets []UploadTarget
	seen := make(map[string]bool)
	for _, ep := range endpoints {
		if ep.Hidden || !ep.UploadProbe {
			continue
		}
		address := strings.TrimSpace(ep.Endpoint)
		u, err := url.Parse(address)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(address, "?#\\") {
			return nil, errors.New("upload test requires an HTTPS endpoint without credentials, query or fragment")
		}
		if u.Port() == "443" {
			u.Host = strings.TrimSuffix(u.Host, ":443")
		}
		origin := "https://" + strings.ToLower(u.Host)
		if seen[origin] {
			return nil, errors.New("only one upload test endpoint per origin is allowed")
		}
		if len(targets) >= 4 {
			return nil, errors.New("at most 4 upload test endpoints are allowed")
		}
		seen[origin] = true
		targets = append(targets, UploadTarget{Origin: origin, Endpoint: address, Name: strings.TrimSpace(ep.Name)})
	}
	return targets, nil
}

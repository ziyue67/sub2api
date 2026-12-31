package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

type CustomEndpoint struct {
	Name            string `json:"name"`
	Endpoint        string `json:"endpoint"`
	Description     string `json:"description"`
	UploadProbe     bool   `json:"upload_probe,omitempty"`
	ProbeViaDefault bool   `json:"probe_via_default,omitempty"`
	Hidden          bool   `json:"hidden,omitempty"`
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

const MaxUploadProbeEndpoints = 8

type UploadTarget struct {
	Origin   string
	Receiver string
	Endpoint string
	Name     string
}

func probeOrigin(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(address, "?#\\") {
		return "", errors.New("upload test requires an HTTPS endpoint without credentials, query or fragment")
	}
	if u.Port() == "443" {
		u.Host = strings.TrimSuffix(u.Host, ":443")
	}
	return "https://" + strings.ToLower(u.Host), nil
}

// Only the selected admin-configured receiver may redeem each ticket.
func UploadTargets(endpoints []CustomEndpoint, apiBaseURL string) ([]UploadTarget, error) {
	var targets []UploadTarget
	seen := make(map[string]bool)
	for _, ep := range endpoints {
		if ep.Hidden || !ep.UploadProbe {
			continue
		}
		address := strings.TrimSpace(ep.Endpoint)
		origin, err := probeOrigin(address)
		if err != nil {
			return nil, err
		}
		receiver := origin
		if ep.ProbeViaDefault {
			receiver, err = probeOrigin(strings.TrimSpace(apiBaseURL))
			if err != nil {
				return nil, errors.New("upload test via default origin requires a valid HTTPS API base URL")
			}
		}
		if seen[origin] {
			return nil, errors.New("only one upload test endpoint per origin is allowed")
		}
		if len(targets) >= MaxUploadProbeEndpoints {
			return nil, fmt.Errorf("at most %d upload test endpoints are allowed", MaxUploadProbeEndpoints)
		}
		seen[origin] = true
		targets = append(targets, UploadTarget{Origin: origin, Receiver: receiver, Endpoint: address, Name: strings.TrimSpace(ep.Name)})
	}
	return targets, nil
}

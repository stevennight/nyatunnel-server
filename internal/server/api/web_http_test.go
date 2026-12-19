package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWebTunnelHTTPSOptions(t *testing.T) {
	p := newPolicyEnv(t)

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "proto="+r.Header.Get("X-Forwarded-Proto"))
	}))
	defer backend.Close()

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	callEdge := func(host, xfp string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("GET", p.ingress.URL+"/ping?a=1", nil)
		req.Host = host
		if xfp != "" {
			req.Header.Set("X-Forwarded-Proto", xfp)
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Default (enableHttps=true, forceHttps=true): HTTP redirects to HTTPS.
	var t1 struct{ Tunnel tunnelView }
	p.admin.must("POST", "/api/v1/tunnels", map[string]any{
		"userId": p.adminID, "deviceId": p.deviceID, "name": "strict", "type": "https",
		"domainId": p.domainID, "subdomain": "strict",
		"localIp": "127.0.0.1", "localPort": localPort(t, backend.URL), "enabled": true,
	}, &t1)
	if !t1.Tunnel.EnableHTTPS || !t1.Tunnel.ForceHTTPS || t1.Tunnel.PublicURL != "https://strict.t.example.com" {
		t.Fatalf("unexpected defaults: %+v", t1.Tunnel)
	}
	if !p.edge.AllowCertificate("strict.t.example.com") {
		t.Fatal("expected AllowCertificate=true when enableHttps=true")
	}
	resp := callEdge("strict.t.example.com", "http")
	resp.Body.Close()
	if resp.StatusCode != http.StatusPermanentRedirect || resp.Header.Get("Location") != "https://strict.t.example.com/ping?a=1" {
		t.Fatalf("expected 308 redirect to https, got %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp = callEdge("strict.t.example.com", "https")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(b) != "proto=https" {
		t.Fatalf("expected 200 proto=https, got %d %q", resp.StatusCode, string(b))
	}

	// 2. HTTP + HTTPS (enableHttps=true, forceHttps=false): both HTTP and HTTPS work directly.
	var t2 struct{ Tunnel tunnelView }
	p.admin.must("POST", "/api/v1/tunnels", map[string]any{
		"userId": p.adminID, "deviceId": p.deviceID, "name": "both", "type": "https",
		"domainId": p.domainID, "subdomain": "both",
		"localIp": "127.0.0.1", "localPort": localPort(t, backend.URL), "enabled": true,
		"enableHttps": true, "forceHttps": false,
	}, &t2)
	if !t2.Tunnel.EnableHTTPS || t2.Tunnel.ForceHTTPS || t2.Tunnel.PublicURL != "https://both.t.example.com" {
		t.Fatalf("unexpected dual-mode tunnel: %+v", t2.Tunnel)
	}
	resp = callEdge("both.t.example.com", "http")
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(b) != "proto=http" {
		t.Fatalf("expected 200 proto=http, got %d %q", resp.StatusCode, string(b))
	}
	resp = callEdge("both.t.example.com", "https")
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(b) != "proto=https" {
		t.Fatalf("expected 200 proto=https, got %d %q", resp.StatusCode, string(b))
	}

	// 3. HTTP-only (enableHttps=false): publicUrl is http://, no cert allowed, HTTPS redirects to HTTP.
	var t3 struct{ Tunnel tunnelView }
	p.admin.must("POST", "/api/v1/tunnels", map[string]any{
		"userId": p.adminID, "deviceId": p.deviceID, "name": "plain", "type": "https",
		"domainId": p.domainID, "subdomain": "plain",
		"localIp": "127.0.0.1", "localPort": localPort(t, backend.URL), "enabled": true,
		"enableHttps": false, "forceHttps": true, // forceHttps must be normalized to false
	}, &t3)
	if t3.Tunnel.EnableHTTPS || t3.Tunnel.ForceHTTPS || t3.Tunnel.PublicURL != "http://plain.t.example.com" {
		t.Fatalf("unexpected http-only tunnel: %+v", t3.Tunnel)
	}
	if p.edge.AllowCertificate("plain.t.example.com") {
		t.Fatal("expected AllowCertificate=false when enableHttps=false")
	}
	resp = callEdge("plain.t.example.com", "http")
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(b) != "proto=http" {
		t.Fatalf("expected 200 proto=http, got %d %q", resp.StatusCode, string(b))
	}
	resp = callEdge("plain.t.example.com", "https")
	resp.Body.Close()
	if resp.StatusCode != http.StatusPermanentRedirect || resp.Header.Get("Location") != "http://plain.t.example.com/ping?a=1" {
		t.Fatalf("expected 308 redirect to http, got %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// 4. Interstitial over HTTP uses a distinct non-Secure cookie name so a prior HTTPS Secure cookie cannot block it.
	p.admin.must("PUT", "/api/v1/tunnels/"+t3.Tunnel.ID, map[string]any{
		"userId": p.adminID, "deviceId": p.deviceID, "name": "plain", "type": "https",
		"domainId": p.domainID, "subdomain": "plain",
		"localIp": "127.0.0.1", "localPort": localPort(t, backend.URL), "enabled": true,
		"enableHttps": false, "forceHttps": false, "interstitial": true,
	}, nil)
	ackReq, _ := http.NewRequest("POST", p.ingress.URL+"/__nyatunnel/continue", nil)
	ackReq.Host = "plain.t.example.com"
	ackReq.Header.Set("X-Forwarded-Proto", "http")
	ackResp, err := noRedirect.Do(ackReq)
	if err != nil {
		t.Fatal(err)
	}
	ackResp.Body.Close()
	var ackCookie *http.Cookie
	for _, c := range ackResp.Cookies() {
		if c.Name == "__nyatunnel_ack_http" {
			ackCookie = c
		}
	}
	if ackCookie == nil || ackCookie.Secure {
		t.Fatalf("expected non-Secure __nyatunnel_ack_http cookie, got %+v", ackResp.Cookies())
	}
	getReq, _ := http.NewRequest("GET", p.ingress.URL+"/ping", nil)
	getReq.Host = "plain.t.example.com"
	getReq.Header.Set("X-Forwarded-Proto", "http")
	getReq.Header.Set("Accept", "text/html")
	getReq.AddCookie(ackCookie)
	getResp, err := noRedirect.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || string(b) != "proto=http" {
		t.Fatalf("expected 200 proto=http after HTTP interstitial ack, got %d %q", getResp.StatusCode, string(b))
	}
}

func TestWebTunnelUpstreamTargets(t *testing.T) {
	p := newPolicyEnv(t)

	httpBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/subpath/go" {
			http.Redirect(w, r, "/subpath/done", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "http:"+r.URL.Path+" host="+r.Host)
	}))
	defer httpBackend.Close()

	httpsBackend := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/subpath/abs" {
			http.Redirect(w, r, "https://"+r.Host+"/subpath/login", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "https:"+r.URL.Path+" host="+r.Host)
	}))
	defer httpsBackend.Close()

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	callEdge := func(host, path, xfp string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("GET", p.ingress.URL+path, nil)
		req.Host = host
		if xfp != "" {
			req.Header.Set("X-Forwarded-Proto", xfp)
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Upstream HTTPS with self-signed cert: fails when skipVerify=false, succeeds when skipVerify=true,
	//    and joins /subpath + rewrites Location redirects.
	var tHTTPS struct{ Tunnel tunnelView }
	p.admin.must("POST", "/api/v1/tunnels", map[string]any{
		"userId": p.adminID, "deviceId": p.deviceID, "name": "up-https", "type": "https",
		"domainId": p.domainID, "subdomain": "up-https",
		"localScheme": "https", "localIp": "127.0.0.1", "localPort": localPort(t, httpsBackend.URL),
		"localPath": "/subpath/", "localTlsSkipVerify": false, "enabled": true,
	}, &tHTTPS)
	if tHTTPS.Tunnel.LocalScheme != "https" || tHTTPS.Tunnel.LocalPath != "/subpath" {
		t.Fatalf("unexpected normalized upstream: %+v", tHTTPS.Tunnel)
	}
	resp := callEdge("up-https.t.example.com", "/hello", "https")
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for unverified self-signed upstream, got %d", resp.StatusCode)
	}

	// Enable localTlsSkipVerify.
	p.admin.must("PUT", "/api/v1/tunnels/"+tHTTPS.Tunnel.ID, map[string]any{
		"userId": p.adminID, "deviceId": p.deviceID, "name": "up-https", "type": "https",
		"domainId": p.domainID, "subdomain": "up-https",
		"localScheme": "https", "localIp": "127.0.0.1", "localPort": localPort(t, httpsBackend.URL),
		"localPath": "/subpath", "localTlsSkipVerify": true, "enabled": true,
	}, nil)
	resp = callEdge("up-https.t.example.com", "/hello", "https")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(b) != "https:/subpath/hello host=up-https.t.example.com" {
		t.Fatalf("expected 200 https:/subpath/hello, got %d %q", resp.StatusCode, string(b))
	}
	resp = callEdge("up-https.t.example.com", "/abs", "https")
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "https://up-https.t.example.com/login" {
		t.Fatalf("expected rewritten Location https://up-https.t.example.com/login, got %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// 2. Auto (protocol passthrough) with separate HTTP & HTTPS ports.
	var tAuto struct{ Tunnel tunnelView }
	p.admin.must("POST", "/api/v1/tunnels", map[string]any{
		"userId": p.adminID, "deviceId": p.deviceID, "name": "up-auto", "type": "https",
		"domainId": p.domainID, "subdomain": "up-auto",
		"localScheme": "auto", "localIp": "127.0.0.1",
		"localPort": localPort(t, httpBackend.URL), "localHttpsPort": localPort(t, httpsBackend.URL),
		"localPath": "/subpath", "localTlsSkipVerify": true,
		"enableHttps": true, "forceHttps": false, "enabled": true,
	}, &tAuto)
	// Wait for device config push by hitting HTTP then HTTPS.
	resp = callEdge("up-auto.t.example.com", "/x", "http")
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(b) != "http:/subpath/x host=up-auto.t.example.com" {
		t.Fatalf("auto http failed: %d %q", resp.StatusCode, string(b))
	}
	resp = callEdge("up-auto.t.example.com", "/go", "http")
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/done" {
		t.Fatalf("auto http redirect rewrite failed: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp = callEdge("up-auto.t.example.com", "/y", "https")
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(b) != "https:/subpath/y host=up-auto.t.example.com" {
		t.Fatalf("auto https failed: %d %q", resp.StatusCode, string(b))
	}
}

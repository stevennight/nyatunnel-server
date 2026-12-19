package api

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/stevennight/nyatunnel-common/tunnelproto"

	"nyatunnel-server/internal/server/auth"
	"nyatunnel-server/internal/server/edge"
	"nyatunnel-server/internal/server/rules"
	"nyatunnel-server/internal/server/store"
)

type tunnelView struct {
	ID                 string  `json:"id"`
	UserID             string  `json:"userId"`
	Username           string  `json:"username"`
	DeviceID           *string `json:"deviceId"`
	DeviceName         string  `json:"deviceName"`
	Name               string  `json:"name"`
	Type               string  `json:"type"`
	DomainID           *string `json:"domainId"`
	Subdomain          *string `json:"subdomain"`
	Host               *string `json:"host"`
	RemotePort         *int    `json:"remotePort"`
	PublicURL          string  `json:"publicUrl"`
	LocalScheme        string  `json:"localScheme"`
	LocalIP            string  `json:"localIp"`
	LocalPort          int     `json:"localPort"`
	LocalHTTPSPort     int     `json:"localHttpsPort"`
	LocalPath          string  `json:"localPath"`
	LocalTLSSkipVerify bool    `json:"localTlsSkipVerify"`
	ClientCanEditLocal bool    `json:"clientCanEditLocal"`
	LocalLoopbackOnly  bool    `json:"localLoopbackOnly"`
	ClientCanToggle    bool    `json:"clientCanToggle"`
	Enabled            bool    `json:"enabled"`
	PausedByClient     bool    `json:"pausedByClient"`
	Note               string  `json:"note"`
	ExpiresAt          *int64  `json:"expiresAt"`
	CreatedAt          int64   `json:"createdAt"`
	UpdatedAt          int64   `json:"updatedAt"`
	AccessPolicy       string  `json:"accessPolicy"`
	BasicUsername      string  `json:"basicUsername"`
	HasPassword        bool    `json:"hasPassword"`
	IPAllowlist        string  `json:"ipAllowlist"`
	Interstitial       bool    `json:"interstitial"`
	HostRewrite        string  `json:"hostRewrite"`
	BandwidthKbps      int     `json:"bandwidthKbps"`
	MaxConns           int     `json:"maxConns"`
	MonthlyQuotaMB     int     `json:"monthlyQuotaMb"`
	QuotaAction        string  `json:"quotaAction"`
	MonthBytes         int64   `json:"monthBytes"`
	// LoginAccess is owner, users or all; LoginUsers are the extra usernames for "users".
	LoginAccess string   `json:"loginAccess"`
	LoginUsers  []string `json:"loginUsers"`
	EnableHTTPS bool     `json:"enableHttps"`
	ForceHTTPS  bool     `json:"forceHttps"`
	ActiveConns int64    `json:"activeConns"`
	// State is running, offline, paused, disabled, expired, over_quota, unassigned, unconfirmed
	// (waiting for the device owner to confirm it on the device) or error.
	State      string `json:"state"`
	StateError string `json:"stateError,omitempty"`
}

func (s *server) viewTunnel(t *store.Tunnel, users, devices map[string]string, month map[string]store.TrafficTotal) tunnelView {
	v := tunnelView{
		ID: t.ID, UserID: t.UserID, Username: users[t.UserID], DeviceID: t.DeviceID, Name: t.Name, Type: t.Type, DomainID: t.DomainID,
		Subdomain: t.Subdomain, Host: t.Host, RemotePort: t.RemotePort, PublicURL: s.Hub.PublicURL(t),
		LocalScheme: t.LocalScheme, LocalIP: t.LocalIP, LocalPort: t.LocalPort,
		LocalHTTPSPort: t.LocalHTTPSPort, LocalPath: t.LocalPath, LocalTLSSkipVerify: t.LocalTLSSkipVerify,
		ClientCanEditLocal: t.ClientCanEditLocal, LocalLoopbackOnly: t.LocalLoopbackOnly, ClientCanToggle: t.ClientCanToggle,
		Enabled: t.Enabled, PausedByClient: t.PausedByClient, Note: t.Note, ExpiresAt: t.ExpiresAt, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		AccessPolicy: t.AccessPolicy, BasicUsername: t.BasicUsername, HasPassword: t.AccessPasswordHash != "", IPAllowlist: t.IPAllowlist,
		Interstitial: t.Interstitial, HostRewrite: t.HostRewrite, BandwidthKbps: t.BandwidthKbps, MaxConns: t.MaxConns,
		MonthlyQuotaMB: t.MonthlyQuotaMB, QuotaAction: t.QuotaAction,
		MonthBytes: month[t.ID].Bytes() + s.Edge.PendingTraffic(t.ID), ActiveConns: s.Edge.Active(t.ID),
		LoginAccess: t.LoginAccess, LoginUsers: []string{},
		EnableHTTPS: t.EnableHTTPS, ForceHTTPS: t.ForceHTTPS,
	}
	for _, id := range t.LoginUsers {
		if name := users[id]; name != "" {
			v.LoginUsers = append(v.LoginUsers, name)
		}
	}
	now := s.now().UnixMilli()
	switch {
	case !t.Enabled:
		v.State = "disabled"
	case t.ExpiresAt != nil && now >= *t.ExpiresAt:
		v.State = "expired"
	case s.Edge.OverQuota(t.ID):
		v.State = "over_quota"
	case t.DeviceID == nil:
		v.State = "unassigned"
	case t.PausedByClient:
		v.State = "paused"
	default:
		v.DeviceName = devices[*t.DeviceID]
		info, online := s.Hub.Online(*t.DeviceID)
		v.State = "offline"
		if online {
			v.State = "running"
			switch st, ok := info.Status[t.ID]; {
			case ok && st.State == tunnelproto.StateError:
				v.State, v.StateError = "error", st.Error
			case ok && st.State == tunnelproto.StateUnconfirmed:
				v.State = "unconfirmed"
			}
		}
	}
	if t.DeviceID != nil && v.DeviceName == "" {
		v.DeviceName = devices[*t.DeviceID]
	}
	return v
}

func (s *server) monthTraffic(r *http.Request) map[string]store.TrafficTotal {
	m, err := s.Store.TrafficByTunnel(r.Context(), edge.MonthStart(s.now()))
	if err != nil {
		s.Log.Warn("month traffic", "err", err)
	}
	return m
}

func (s *server) deviceNames(r *http.Request) map[string]string {
	ds, _ := s.Store.Devices(r.Context(), "")
	out := map[string]string{}
	for _, d := range ds {
		out[d.ID] = d.Name
	}
	return out
}

func (s *server) handleListTunnels(w http.ResponseWriter, r *http.Request, p *principal) {
	scope := p.user.ID
	if p.admin() {
		scope = r.URL.Query().Get("userId")
	}
	tunnels, err := s.Store.Tunnels(r.Context(), scope)
	if err != nil {
		s.fail(w, "list tunnels", err)
		return
	}
	users, devices, month := s.usernames(r), s.deviceNames(r), s.monthTraffic(r)
	out := make([]tunnelView, 0, len(tunnels))
	for _, t := range tunnels {
		out = append(out, s.viewTunnel(t, users, devices, month))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tunnels": out})
}

// tunnelInput is the full editable state of a tunnel (POST and PUT).
type tunnelInput struct {
	UserID             string  `json:"userId"`
	DeviceID           *string `json:"deviceId"`
	Name               string  `json:"name"`
	Type               string  `json:"type"`
	DomainID           *string `json:"domainId"`
	Subdomain          *string `json:"subdomain"`
	RemotePort         *int    `json:"remotePort"` // tcp/udp: nil or 0 picks a free port from the pool
	LocalScheme        string  `json:"localScheme"`
	LocalIP            string  `json:"localIp"`
	LocalPort          int     `json:"localPort"`
	LocalHTTPSPort     int     `json:"localHttpsPort"`
	LocalPath          string  `json:"localPath"`
	LocalTLSSkipVerify bool    `json:"localTlsSkipVerify"`
	ClientCanEditLocal bool    `json:"clientCanEditLocal"`
	LocalLoopbackOnly  bool    `json:"localLoopbackOnly"`
	ClientCanToggle    bool    `json:"clientCanToggle"`
	Enabled            bool    `json:"enabled"`
	Note               string  `json:"note"`
	ExpiresAt          *int64  `json:"expiresAt"`

	AccessPolicy   string  `json:"accessPolicy"`
	AccessPassword *string `json:"accessPassword"` // nil or "" keeps the current password
	BasicUsername  string  `json:"basicUsername"`
	IPAllowlist    string  `json:"ipAllowlist"`
	Interstitial   bool    `json:"interstitial"`
	HostRewrite    string  `json:"hostRewrite"`
	BandwidthKbps  int     `json:"bandwidthKbps"`
	MaxConns       int     `json:"maxConns"`
	MonthlyQuotaMB int     `json:"monthlyQuotaMb"`
	QuotaAction    string  `json:"quotaAction"`
	// Login gate scope: owner (default), users (owner + LoginUsers) or all.
	LoginAccess string   `json:"loginAccess"`
	LoginUsers  []string `json:"loginUsers"` // usernames
	// Web (type = "https") protocol flags; nil defaults to true on create or keeps the current value on update.
	EnableHTTPS *bool `json:"enableHttps"`
	ForceHTTPS  *bool `json:"forceHttps"`
}

func (s *server) handleCreateTunnel(w http.ResponseWriter, r *http.Request, p *principal) {
	var in tunnelInput
	if !decode(w, r, &in) {
		return
	}
	now := s.now().UnixMilli()
	t := &store.Tunnel{ID: auth.NewID("tun_"), CreatedAt: now}
	if !p.admin() && !s.selfService(w, r, p, &in, nil) {
		return
	}
	if !s.applyTunnelInput(w, r, t, &in, nil) {
		return
	}
	t.UpdatedAt = now
	if err := s.Store.SaveTunnel(r.Context(), t); err != nil {
		s.fail(w, "create tunnel", err)
		return
	}
	s.changed(r.Context(), deref(t.DeviceID))
	s.audit(r, p, "tunnel.create", t.ID, t.Name+" "+s.Hub.PublicURL(t))
	writeJSON(w, http.StatusCreated, map[string]any{"tunnel": s.viewTunnel(t, s.usernames(r), s.deviceNames(r), s.monthTraffic(r))})
}

func (s *server) handleUpdateTunnel(w http.ResponseWriter, r *http.Request, p *principal) {
	var in tunnelInput
	if !decode(w, r, &in) {
		return
	}
	old, err := s.Store.TunnelByID(r.Context(), r.PathValue("id"))
	if err != nil || !p.owns(old.UserID) {
		writeError(w, http.StatusNotFound, "not_found", "")
		return
	}
	if !p.admin() && !s.selfService(w, r, p, &in, old) {
		return
	}
	t := *old
	if !s.applyTunnelInput(w, r, &t, &in, old) {
		return
	}
	t.UpdatedAt = s.now().UnixMilli()
	if err := s.Store.SaveTunnel(r.Context(), &t); err != nil {
		s.fail(w, "update tunnel", err)
		return
	}
	s.changed(r.Context(), deref(old.DeviceID), deref(t.DeviceID))
	s.audit(r, p, "tunnel.update", t.ID, t.Name+" "+s.Hub.PublicURL(&t))
	writeJSON(w, http.StatusOK, map[string]any{"tunnel": s.viewTunnel(&t, s.usernames(r), s.deviceNames(r), s.monthTraffic(r))})
}

func (s *server) handleDeleteTunnel(w http.ResponseWriter, r *http.Request, p *principal) {
	t, err := s.Store.TunnelByID(r.Context(), r.PathValue("id"))
	if err != nil || !p.owns(t.UserID) {
		writeError(w, http.StatusNotFound, "not_found", "")
		return
	}
	if err := s.Store.DeleteTunnel(r.Context(), t.ID); err != nil {
		s.fail(w, "delete tunnel", err)
		return
	}
	s.changed(r.Context(), deref(t.DeviceID))
	s.audit(r, p, "tunnel.delete", t.ID, t.Name)
	writeOK(w)
}

// selfService checks a normal user's own tunnel change against their quota and tightens it to
// the quota's caps. Anything beyond the quota must go through a tunnel request.
func (s *server) selfService(w http.ResponseWriter, r *http.Request, p *principal, in *tunnelInput, old *store.Tunnel) bool {
	deny := func(code, msg string) bool {
		writeError(w, http.StatusForbidden, code, msg)
		return false
	}
	q := p.user.Quota
	if !q.Enabled {
		return deny("self_service_disabled", "你的账号未开通自助创建，请提交隧道申请")
	}
	in.UserID = p.user.ID
	if !q.AllowsType(in.Type) {
		return deny("type_not_allowed", "你的额度不允许自助创建该类型的隧道，请提交申请")
	}
	if old == nil {
		n, err := s.Store.TunnelCount(r.Context(), p.user.ID)
		if err != nil {
			s.fail(w, "tunnel count", err)
			return false
		}
		if q.MaxTunnels > 0 && n >= q.MaxTunnels {
			return deny("tunnel_limit", "隧道数量已达到额度上限，请提交申请")
		}
	}
	if q.MaxBandwidthKbps > 0 && (in.BandwidthKbps <= 0 || in.BandwidthKbps > q.MaxBandwidthKbps) {
		in.BandwidthKbps = q.MaxBandwidthKbps
	}
	if q.MaxDays > 0 {
		limit := s.now().Add(time.Duration(q.MaxDays) * 24 * time.Hour).UnixMilli()
		if old != nil && old.ExpiresAt != nil && *old.ExpiresAt > limit {
			limit = *old.ExpiresAt // an admin granted longer; editing must not shorten it unexpectedly
		}
		if in.ExpiresAt == nil || *in.ExpiresAt <= 0 || *in.ExpiresAt > limit {
			in.ExpiresAt = &limit
		}
	}
	if q.Interstitial && in.Type == store.TypeHTTPS {
		in.Interstitial = true
	}
	// Normal users cannot disable loopback-only restriction via self-service; non-loopback targets
	// require an administrator's approval through a tunnel request.
	if old == nil || old.LocalLoopbackOnly {
		in.LocalLoopbackOnly = true
	}
	return true
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// applyTunnelInput validates in and copies it onto t. old is nil for a new tunnel.
func (s *server) applyTunnelInput(w http.ResponseWriter, r *http.Request, t *store.Tunnel, in *tunnelInput, old *store.Tunnel) bool {
	ctx := r.Context()
	bad := func(code, msg string) bool {
		writeError(w, http.StatusBadRequest, code, msg)
		return false
	}
	in.Name = strings.TrimSpace(in.Name)
	if err := rules.TunnelName(in.Name); err != nil {
		s.fail(w, "tunnel", err)
		return false
	}
	owner, err := s.Store.UserByID(ctx, in.UserID)
	if err != nil || owner.DisabledAt != nil {
		return bad("invalid_user", "请选择隧道所属用户（不能是已禁用的账号）")
	}
	if in.DeviceID != nil && *in.DeviceID == "" {
		in.DeviceID = nil
	}
	if in.DeviceID != nil {
		d, err := s.Store.DeviceByID(ctx, *in.DeviceID)
		if err != nil || d.UserID != owner.ID || d.RevokedAt != nil {
			return bad("invalid_device", "设备必须属于该用户且未被吊销")
		}
	}
	if in.ExpiresAt != nil && *in.ExpiresAt <= 0 {
		in.ExpiresAt = nil
	}
	if old != nil && old.Type != in.Type {
		return bad("type_immutable", "隧道类型创建后不能修改")
	}

	t.UserID, t.DeviceID, t.Name, t.Type = owner.ID, in.DeviceID, in.Name, in.Type
	t.ClientCanEditLocal, t.LocalLoopbackOnly, t.ClientCanToggle = in.ClientCanEditLocal, in.LocalLoopbackOnly, in.ClientCanToggle
	t.Enabled, t.Note, t.ExpiresAt = in.Enabled, strings.TrimSpace(in.Note), in.ExpiresAt
	if old == nil || (old.DeviceID != nil && in.DeviceID != nil && *old.DeviceID != *in.DeviceID) {
		t.PausedByClient = false // a new device starts with the tunnel running
	}

	switch in.Type {
	case store.TypeHTTPS:
		scheme, localHost, localPath, err := rules.WebLocalTarget(in.LocalScheme, in.LocalIP, in.LocalPort, in.LocalHTTPSPort, in.LocalPath, in.LocalLoopbackOnly)
		if err != nil {
			s.fail(w, "tunnel", err)
			return false
		}
		localPort := in.LocalPort
		if localPort == 0 {
			if scheme == store.SchemeHTTPS {
				localPort = 443
			} else {
				localPort = 80
			}
		}
		localHTTPSPort := in.LocalHTTPSPort
		if scheme == store.SchemeAuto && localHTTPSPort == 0 {
			localHTTPSPort = 443
		}
		t.LocalScheme, t.LocalIP, t.LocalPort, t.LocalHTTPSPort, t.LocalPath = scheme, localHost, localPort, localHTTPSPort, localPath
		t.LocalTLSSkipVerify = in.LocalTLSSkipVerify && (scheme == store.SchemeHTTPS || scheme == store.SchemeAuto)
		enableHTTPS := true
		forceHTTPS := true
		if old != nil {
			enableHTTPS = old.EnableHTTPS
			forceHTTPS = old.ForceHTTPS
		}
		if in.EnableHTTPS != nil {
			enableHTTPS = *in.EnableHTTPS
		}
		if in.ForceHTTPS != nil {
			forceHTTPS = *in.ForceHTTPS
		}
		if !enableHTTPS {
			forceHTTPS = false
		}
		t.EnableHTTPS, t.ForceHTTPS = enableHTTPS, forceHTTPS
		if in.DomainID == nil {
			return bad("domain_required", "请选择域名")
		}
		d, err := s.Store.DomainByID(ctx, *in.DomainID)
		if err != nil {
			return bad("invalid_domain", "域名不存在")
		}
		if d.Kind == store.DomainCustom {
			if (d.OwnerUserID != nil && *d.OwnerUserID != owner.ID) || (d.OwnerUserID == nil && !owner.IsAdmin()) {
				return bad("domain_not_owned", "该自定义域名属于其他用户")
			}
			if d.Status == store.DomainPending || d.Status == store.DomainDisabled {
				return bad("domain_not_approved", "该自定义域名尚未批准或已停用")
			}
			host := d.Name
			t.DomainID, t.Subdomain, t.Host, t.RemotePort = &d.ID, nil, &host, nil
			break
		}
		if in.Subdomain == nil {
			return bad("domain_required", "请填写子域名")
		}
		sub := strings.ToLower(strings.TrimSpace(*in.Subdomain))
		prefix := ""
		if !owner.IsAdmin() {
			if !d.AllowUsers {
				return bad("domain_admin_only", "该域名仅限管理员使用")
			}
			prefix = owner.Username + "-"
		}
		unchanged := old != nil && old.Subdomain != nil && *old.Subdomain == sub && deref(old.DomainID) == d.ID
		if !unchanged {
			if err := rules.Subdomain(sub, prefix); err != nil {
				s.fail(w, "tunnel", err)
				return false
			}
		}
		host := sub + "." + d.Name
		t.DomainID, t.Subdomain, t.Host, t.RemotePort = &d.ID, &sub, &host, nil
	case store.TypeTCP, store.TypeUDP, store.TypeTCPUDP:
		if err := rules.LocalTarget(strings.TrimSpace(in.LocalIP), in.LocalPort, in.LocalLoopbackOnly); err != nil {
			s.fail(w, "tunnel", err)
			return false
		}
		t.LocalScheme, t.LocalIP, t.LocalPort, t.LocalHTTPSPort, t.LocalPath, t.LocalTLSSkipVerify = "", strings.TrimSpace(in.LocalIP), in.LocalPort, 0, "", false
		port, err := s.pickPort(ctx, in.Type, in.RemotePort, t.ID)
		if err != nil {
			s.fail(w, "tunnel", err)
			return false
		}
		t.DomainID, t.Subdomain, t.Host, t.RemotePort = nil, nil, nil, &port
		t.EnableHTTPS, t.ForceHTTPS = false, false
	default:
		return bad("invalid_type", "类型必须是 https、tcp、udp 或 tcpudp")
	}
	return s.applyPolicy(ctx, w, t, in, old)
}

// loginScope validates the login gate scope and resolves usernames to ids (sorted, unique).
func (s *server) loginScope(ctx context.Context, w http.ResponseWriter, in *tunnelInput, ownerID string) (string, []string, bool) {
	access := in.LoginAccess
	if access == "" {
		access = store.LoginOwner
	}
	if access != store.LoginOwner && access != store.LoginUsers && access != store.LoginAll {
		writeError(w, http.StatusBadRequest, "invalid_login_access", "登录门禁范围无效")
		return "", nil, false
	}
	ids := []string{}
	if access != store.LoginUsers {
		return access, ids, true
	}
	seen := map[string]bool{}
	for _, name := range in.LoginUsers {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		u, err := s.Store.UserByName(ctx, name)
		if err != nil || u.DisabledAt != nil {
			writeError(w, http.StatusBadRequest, "unknown_user", "用户 "+name+" 不存在或已禁用")
			return "", nil, false
		}
		if u.ID != ownerID && !seen[u.ID] {
			seen[u.ID] = true
			ids = append(ids, u.ID)
		}
	}
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "login_users_required", "请填写允许访问的用户")
		return "", nil, false
	}
	sort.Strings(ids)
	return access, ids, true
}

var hostRewriteRE = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?$`)

// applyPolicy validates the access policy and limits.
func (s *server) applyPolicy(ctx context.Context, w http.ResponseWriter, t *store.Tunnel, in *tunnelInput, old *store.Tunnel) bool {
	bad := func(code, msg string) bool {
		writeError(w, http.StatusBadRequest, code, msg)
		return false
	}
	policy := in.AccessPolicy
	if policy == "" {
		policy = store.PolicyPublic
	}
	switch policy {
	case store.PolicyPublic, store.PolicyPassword, store.PolicyBasic, store.PolicyLogin:
	default:
		return bad("invalid_policy", "访问策略无效")
	}
	if t.Type != store.TypeHTTPS && policy != store.PolicyPublic {
		return bad("policy_https_only", "访问密码 / Basic / 登录门禁只适用于 HTTPS 隧道；TCP / UDP 请使用 IP 白名单")
	}
	if t.Type != store.TypeHTTPS && (in.Interstitial || in.HostRewrite != "") {
		return bad("policy_https_only", "首次访问提示页与 Host 改写只适用于 HTTPS 隧道")
	}
	if _, err := edge.ParseAllowlist(in.IPAllowlist); err != nil {
		return bad("invalid_allowlist", "IP 白名单格式不正确，应为 IP 或 CIDR，用逗号分隔")
	}
	if in.HostRewrite != "" && !hostRewriteRE.MatchString(in.HostRewrite) {
		return bad("invalid_host_rewrite", "Host 改写应为主机名，可带端口")
	}
	if in.BandwidthKbps < 0 || in.MaxConns < 0 || in.MonthlyQuotaMB < 0 {
		return bad("invalid_limit", "限制不能为负数")
	}
	if in.QuotaAction == "" {
		in.QuotaAction = "pause"
	}
	if in.QuotaAction != "pause" && in.QuotaAction != "alert" {
		return bad("invalid_quota_action", "超额动作必须是 pause 或 alert")
	}

	rev := t.PolicyRev
	if old != nil && (old.AccessPolicy != policy || old.BasicUsername != in.BasicUsername) {
		rev++
	}
	hash := t.AccessPasswordHash
	if policy == store.PolicyPassword || policy == store.PolicyBasic {
		if in.AccessPassword != nil && *in.AccessPassword != "" {
			if len([]rune(*in.AccessPassword)) < 6 {
				return bad("weak_access_password", "访问密码至少 6 个字符")
			}
			h, err := auth.HashSecret(*in.AccessPassword)
			if err != nil {
				s.fail(w, "access password", err)
				return false
			}
			hash = h
			rev++
		}
		if hash == "" {
			return bad("access_password_required", "请设置访问密码")
		}
	} else {
		hash = ""
	}
	if policy == store.PolicyBasic && strings.TrimSpace(in.BasicUsername) == "" {
		return bad("basic_username_required", "请设置 Basic 认证用户名")
	}
	access, loginUsers, ok := s.loginScope(ctx, w, in, t.UserID)
	if !ok {
		return false
	}
	if old != nil && (old.LoginAccess != access || strings.Join(old.LoginUsers, ",") != strings.Join(loginUsers, ",")) {
		rev++ // narrowing who may enter must sign out everyone who entered under the old rule
	}
	t.LoginAccess, t.LoginUsers = access, loginUsers
	t.AccessPolicy, t.AccessPasswordHash, t.BasicUsername, t.PolicyRev = policy, hash, strings.TrimSpace(in.BasicUsername), rev
	t.IPAllowlist, t.Interstitial, t.HostRewrite = strings.TrimSpace(in.IPAllowlist), in.Interstitial, strings.TrimSpace(in.HostRewrite)
	t.BandwidthKbps, t.MaxConns, t.MonthlyQuotaMB, t.QuotaAction = in.BandwidthKbps, in.MaxConns, in.MonthlyQuotaMB, in.QuotaAction
	return true
}

// pickPort validates a requested port against the pools, or picks the lowest free one. A tcpudp
// tunnel needs the port in a TCP pool and a UDP pool, free for both protocols.
func (s *server) pickPort(ctx context.Context, tunnelType string, requested *int, selfID string) (int, error) {
	pools, err := s.Store.PortPools(ctx)
	if err != nil {
		return 0, err
	}
	var protos []string
	if store.UsesTCP(tunnelType) {
		protos = append(protos, store.TypeTCP)
	}
	if store.UsesUDP(tunnelType) {
		protos = append(protos, store.TypeUDP)
	}
	used := map[string]map[int]string{}
	for _, proto := range protos {
		if used[proto], err = s.Store.UsedPorts(ctx, proto); err != nil {
			return 0, err
		}
	}
	label := strings.ToUpper(strings.Join(protos, "+"))
	inPool := func(port int) bool {
		for _, proto := range protos {
			found := false
			for _, p := range pools {
				found = found || (p.Proto == proto && port >= p.RangeStart && port <= p.RangeEnd)
			}
			if !found {
				return false
			}
		}
		return true
	}
	// free: no other tunnel uses the port for any of the protocols.
	free := func(port int) bool {
		for _, proto := range protos {
			if id, taken := used[proto][port]; taken && id != selfID {
				return false
			}
		}
		return true
	}
	mine := func(port int) bool {
		for _, proto := range protos {
			if used[proto][port] != selfID {
				return false
			}
		}
		return true
	}
	if requested != nil && *requested != 0 {
		port := *requested
		if mine(port) {
			return port, nil // unchanged: keep it even if its pool was removed
		}
		if !inPool(port) {
			return 0, &rules.Error{Code: "port_not_in_pool", Message: "端口不在 " + label + " 端口池内"}
		}
		if !free(port) {
			return 0, &rules.Error{Code: "port_taken", Message: "端口已被其他隧道占用"}
		}
		return port, nil
	}
	for _, p := range pools {
		if p.Proto != protos[0] {
			continue
		}
		for port := p.RangeStart; port <= p.RangeEnd; port++ {
			if inPool(port) && free(port) {
				return port, nil
			}
		}
	}
	msg := "没有可用的 " + label + " 端口，请先在端口池中添加范围"
	if len(protos) == 2 {
		msg = "没有同时空闲的 TCP 和 UDP 端口：TCP+UDP 隧道需要端口同时位于 TCP 与 UDP 端口池内"
	}
	return 0, &rules.Error{Code: "pool_exhausted", Message: msg}
}

type portPoolView struct {
	ID    string `json:"id"`
	Proto string `json:"proto"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	Used  int    `json:"used"`
}

func (s *server) handleListPortPools(w http.ResponseWriter, r *http.Request, p *principal) {
	pools, err := s.Store.PortPools(r.Context())
	if err != nil {
		s.fail(w, "list port pools", err)
		return
	}
	used := map[string]map[int]string{}
	for _, proto := range []string{store.TypeTCP, store.TypeUDP} {
		used[proto], _ = s.Store.UsedPorts(r.Context(), proto)
	}
	out := []portPoolView{}
	for _, pp := range pools {
		v := portPoolView{ID: pp.ID, Proto: pp.Proto, Start: pp.RangeStart, End: pp.RangeEnd}
		for port := range used[pp.Proto] {
			if port >= pp.RangeStart && port <= pp.RangeEnd {
				v.Used++
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"portPools": out})
}

func (s *server) handleCreatePortPool(w http.ResponseWriter, r *http.Request, p *principal) {
	var body struct {
		Proto string `json:"proto"`
		Start int    `json:"start"`
		End   int    `json:"end"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Proto != store.TypeTCP && body.Proto != store.TypeUDP {
		writeError(w, http.StatusBadRequest, "invalid_proto", "协议必须是 tcp 或 udp")
		return
	}
	if body.Start < 1024 || body.End > 65535 || body.End < body.Start || body.End-body.Start > 10000 {
		writeError(w, http.StatusBadRequest, "invalid_range", "端口范围须在 1024–65535 内，且一次最多 10000 个")
		return
	}
	pp := &store.PortPool{ID: auth.NewID("pp_"), Proto: body.Proto, RangeStart: body.Start, RangeEnd: body.End, CreatedAt: s.now().UnixMilli()}
	if err := s.Store.CreatePortPool(r.Context(), pp); err != nil {
		s.fail(w, "create port pool", err)
		return
	}
	s.audit(r, p, "port_pool.create", pp.ID, body.Proto)
	writeJSON(w, http.StatusCreated, map[string]any{"portPool": portPoolView{ID: pp.ID, Proto: pp.Proto, Start: pp.RangeStart, End: pp.RangeEnd}})
}

func (s *server) handleDeletePortPool(w http.ResponseWriter, r *http.Request, p *principal) {
	id := r.PathValue("id")
	pool, err := s.Store.PortPoolByID(r.Context(), id)
	if err != nil {
		s.fail(w, "delete port pool", err)
		return
	}
	if n, err := s.Store.PortsInRange(r.Context(), pool.Proto, pool.RangeStart, pool.RangeEnd); err != nil || n > 0 {
		writeError(w, http.StatusConflict, "pool_in_use", "仍有隧道使用该范围内的端口")
		return
	}
	if err := s.Store.DeletePortPool(r.Context(), id); err != nil {
		s.fail(w, "delete port pool", err)
		return
	}
	s.audit(r, p, "port_pool.delete", id, "")
	writeOK(w)
}

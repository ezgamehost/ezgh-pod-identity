package agent

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"github.com/ezgamehost/ezgh-pod-identity/internal/kit/ids"
)

// Address is the IPv4 address that the CNI puts on the node's ezgh-pia link.
const Address = "169.254.170.23"

type guestBinding struct {
	addr netip.Addr
	uid  string
}

// BindGuest confines a single-Pod worker's agent to its lease. Call before serving.
// Ordinary DaemonSet agents handle multiple Pods and have no such binding.
func (a *Agent) BindGuest(ip, uid string) error {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() || !addr.IsGlobalUnicast() || !ids.IsUUID(uid) {
		return errors.New("guest mode requires the leased Pod IPv4 address and Pod UID")
	}
	a.guest = &guestBinding{addr: addr, uid: uid}
	return nil
}

// The agent is directly connected to the veth. Forwarding headers have no authority.
func (g *guestBinding) local(r *http.Request) bool {
	src, err := netip.ParseAddrPort(r.RemoteAddr)
	return err == nil && src.Addr() == g.addr && (r.Host == Address || r.Host == Address+":80")
}

// matches only rejects projected service-account tokens meant for other Pods. The
// contents are untrusted until kubernetes-api's live TokenReview (including audience,
// signature and revocation checks). Never grant credentials on the strength of this test.
func (g *guestBinding) matches(token string) bool {
	header, rest, ok := strings.Cut(token, ".")
	if !ok || header == "" {
		return false
	}
	payload, sig, ok := strings.Cut(rest, ".")
	if !ok || sig == "" || strings.Contains(sig, ".") {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return false
	}
	var claims struct {
		Kubernetes struct {
			Pod struct {
				UID string `json:"uid"`
			} `json:"pod"`
		} `json:"kubernetes.io"`
	}
	return json.Unmarshal(raw, &claims) == nil && claims.Kubernetes.Pod.UID == g.uid
}

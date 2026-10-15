// Package proto is the host↔guest wire protocol: newline-delimited JSON over
// a single vsock connection that the guest agent opens to the host once it is
// ready. The guest sends Hello first, then answers Requests in order.
package proto

// HostPort is the vsock port the host listens on for the guest agent.
const HostPort = 1025

// GuestPort is the vsock port the host listens on for connections the guest
// opens for its programs. Each starts with one header line naming its kind.
const GuestPort = 1027

// PublishPort is the vsock port agentd listens on for published ports: the
// host opens one connection per client of a Mac port, starting with the line
// "<guest port>\n", and agentd connects it to 127.0.0.1:<guest port>.
const PublishPort = 1028

// ProxyAddr is where agentd listens, inside the guest, for programs' HTTP proxy
// traffic, which it forwards to the host's egress gate (HeaderProxy).
const ProxyAddr = "127.0.0.1:3128"

// ContainerProxyAddr is agentd's second proxy listener, forwarded with
// HeaderProxyPlain. Containers reach it through slirp4netns as 10.0.2.2.
const ContainerProxyAddr = "127.0.0.1:3129"

// ProxyEnv points programs in the guest at ProxyAddr. Both spellings: tools
// read one or the other. A new slice each call, so callers may append to it.
func ProxyEnv() []string {
	const url = "http://" + ProxyAddr
	return []string{
		"HTTP_PROXY=" + url, "HTTPS_PROXY=" + url,
		"http_proxy=" + url, "https_proxy=" + url,
		"NO_PROXY=localhost,127.0.0.1,proxy", "no_proxy=localhost,127.0.0.1,proxy",
	}
}

// HeaderProxy marks a GuestPort connection carrying the HTTP proxy protocol
// to the sandbox's egress gate.
const HeaderProxy = "proxy"

// HeaderProxyPlain is HeaderProxy without credential injection: the gate
// never decrypts these connections. For containers, which don't trust
// isolagent's CA (so an intercepted connection would fail their certificate
// check) and get no credentials anyway.
const HeaderProxyPlain = "proxy-plain"

// HeaderCreds marks a GuestPort connection to the credential endpoint, which
// programs in the guest reach at CredsAddr.
const HeaderCreds = "creds"

// HeaderTunnel marks a GuestPort connection for a Mac port: "tunnel <port>".
const HeaderTunnel = "tunnel"

// CredsAddr is where agentd listens for the credential endpoint in the guest.
const CredsAddr = "127.0.0.1:8181"

// Hello is the first message the guest sends after connecting.
type Hello struct {
	// Uptime is the guest's /proc/uptime at the moment agentd connected,
	// i.e. kernel boot + init time as seen from inside the guest.
	Uptime float64 `json:"uptime"`
	Kernel string  `json:"kernel"`
}

type Request struct {
	ID   int      `json:"id"`
	Op   string   `json:"op"` // "ping", "exec", "poweroff"
	Argv []string `json:"argv,omitempty"`
}

type Response struct {
	ID     int    `json:"id"`
	Exit   int    `json:"exit"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

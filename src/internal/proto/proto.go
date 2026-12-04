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

// HeaderOpenURL marks a GuestPort connection asking the host to open a link in
// its browser: the guest sends the URL as one line and gets "ok..." or
// "error: <why>" back. Programs reach it at OpenURLAddr, usually through
// OpenURLCommand (BROWSER, xdg-open).
const HeaderOpenURL = "open-url"

// OpenURLAddr is where agentd listens for open-URL requests in the guest.
const OpenURLAddr = "127.0.0.1:8182"

// OpenURLCommand is the program in the guest that sends a link to the host
// (agentd's open-url mode); BROWSER points at it.
const OpenURLCommand = "/usr/local/bin/isolagent-open"

// Hello is the first message the guest sends after connecting.
type Hello struct {
	// Uptime is the guest's /proc/uptime at the moment agentd connected,
	// i.e. kernel boot + init time as seen from inside the guest.
	Uptime float64 `json:"uptime"`
	Kernel string  `json:"kernel"`
	// Features names what this agentd can do beyond the first protocol, so
	// the host can refuse what an older one in an image would get wrong.
	Features []string `json:"features,omitempty"`
}

// FeatureOpenURL: agentd has the open-url mode and listens at OpenURLAddr. An
// agentd from an image built before it would take "agentd open-url" for a
// start of the agent, so the host installs OpenURLCommand only when it has this.
const FeatureOpenURL = "open-url"

// FeatureStderr: sessions can ask for stderr apart from stdout
// (SessionHeader.SeparateStderr).
const FeatureStderr = "stderr"

type Request struct {
	ID   int      `json:"id"`
	Op   string   `json:"op"` // "ping", "exec", "poweroff", "stats", ...
	Argv []string `json:"argv,omitempty"`
}

type Response struct {
	ID     int    `json:"id"`
	Exit   int    `json:"exit"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Stats is agentd's answer to "stats", as JSON in Response.Output: what the
// guest's /proc says, for isolagent top. CPU counters are cumulative jiffies;
// a percentage needs two samples.
type Stats struct {
	CPUs      int    `json:"cpus"`
	CPUTotal  uint64 `json:"cpu_total"` // all fields of /proc/stat's "cpu" line
	CPUIdle   uint64 `json:"cpu_idle"`  // idle + iowait
	MemTotal  uint64 `json:"mem_total"` // bytes
	MemAvail  uint64 `json:"mem_avail"` // bytes
	DiskTotal uint64 `json:"disk_total"`
	DiskFree  uint64 `json:"disk_free"` // bytes available to non-root
}

// Procs is agentd's answer to "procs": every process with its cumulative CPU
// time, and the CPU total from /proc/stat to compare it against. The host
// works out percentages between two answers, so agentd keeps no state.
type Procs struct {
	CPUs     int    `json:"cpus"`
	CPUTotal uint64 `json:"cpu_total"` // as in Stats
	List     []Proc `json:"list"`
}

// Proc is one guest process.
type Proc struct {
	PID   int    `json:"pid"`
	Name  string `json:"name"`          // comm
	Cmd   string `json:"cmd,omitempty"` // cmdline, shortened; empty for kernel threads
	RSS   uint64 `json:"rss"`           // bytes
	Ticks uint64 `json:"ticks"`         // utime + stime, in jiffies
}

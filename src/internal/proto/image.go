package proto

// ImageConfigPath is where a built image keeps its settings. The image
// builder writes it; agentd reads it when it runs from that image.
const ImageConfigPath = "/etc/isolagent/image.json"

// ImageConfig is the content of ImageConfigPath: what a session in the image
// starts with, and where the image came from.
type ImageConfig struct {
	Env              []string `json:"env"`
	User             string   `json:"user"`
	WorkingDir       string   `json:"workdir"`
	Entrypoint       []string `json:"entrypoint"`
	Cmd              []string `json:"cmd"`
	Base             string   `json:"base"`              // FROM reference @ digest
	DockerfileSHA256 string   `json:"dockerfile_sha256"` // of the exact Dockerfile built
	Built            string   `json:"built"`             // RFC 3339, UTC
	Kits             []KitRef `json:"kits,omitempty"`    // built in after the Dockerfile, in order
}

// KitRef is a kit built into an image: its name and the digest of its folder.
type KitRef struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

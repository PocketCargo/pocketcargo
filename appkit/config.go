package appkit

import "time"

type Config struct {
	AppName         string
	Edition         string
	HTTPAddr        string
	DataDir         string
	ShutdownTimeout time.Duration
	UIDir           string
	TLSCertFile     string
	TLSKeyFile      string
}

func (c Config) withDefaults() Config {
	out := c
	if out.AppName == "" {
		out.AppName = "pocketcargo"
	}
	if out.Edition == "" {
		out.Edition = "pocketcargo"
	}
	if out.HTTPAddr == "" {
		out.HTTPAddr = ":8090"
	}
	if out.ShutdownTimeout <= 0 {
		out.ShutdownTimeout = 10 * time.Second
	}
	return out
}

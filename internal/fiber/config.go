package fiber

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"time"

	"go.yaml.in/yaml/v3"
)

var (
	nodeName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	envName  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	bearer   = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
)

type NodeInfo struct {
	Name    string   `json:"name" yaml:"name" jsonschema:"Canonical node name"`
	Network string   `json:"network" yaml:"network"`
	Role    string   `json:"role,omitempty" yaml:"role"`
	Aliases []string `json:"aliases,omitempty" yaml:"aliases"`
}

type node struct {
	NodeInfo `yaml:",inline"`
	RPCURL   string `yaml:"rpc_url"`
	TokenEnv string `yaml:"token_env"`
	token    string
}

type Config struct {
	Listen     string        `yaml:"listen"`
	RPCTimeout time.Duration `yaml:"rpc_timeout"`
	Nodes      []node        `yaml:"nodes"`
	names      map[string]int
}

func LoadConfig(reader io.Reader, lookupEnv func(string) string) (Config, error) {
	config := Config{Listen: "127.0.0.1:8765", RPCTimeout: 5 * time.Second}
	decoder := yaml.NewDecoder(reader)
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("invalid YAML configuration: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("configuration must contain exactly one YAML document")
	}
	if _, port, err := net.SplitHostPort(config.Listen); err != nil || port == "" {
		return Config{}, errors.New("listen must be a host:port address")
	}
	if config.RPCTimeout <= 0 || config.RPCTimeout > time.Minute {
		return Config{}, errors.New("rpc_timeout must be greater than 0s and at most 60s")
	}
	if len(config.Nodes) == 0 {
		return Config{}, errors.New("configure at least one node")
	}
	config.names = make(map[string]int)
	for index := range config.Nodes {
		entry := &config.Nodes[index]
		for _, name := range append([]string{entry.Name}, entry.Aliases...) {
			if !nodeName.MatchString(name) {
				return Config{}, fmt.Errorf("invalid node name or alias at nodes[%d]", index)
			}
			if _, exists := config.names[name]; exists {
				return Config{}, fmt.Errorf("duplicate node name or alias %q", name)
			}
			config.names[name] = index
		}
		if entry.Network == "" {
			return Config{}, fmt.Errorf("node %q requires a network", entry.Name)
		}
		upstream, err := url.Parse(entry.RPCURL)
		if err != nil || (upstream.Scheme != "http" && upstream.Scheme != "https") ||
			upstream.Hostname() == "" || upstream.User != nil || upstream.ForceQuery ||
			upstream.RawQuery != "" || upstream.Fragment != "" {
			return Config{}, fmt.Errorf("node %q requires an HTTP(S) RPC URL without credentials, query or fragment", entry.Name)
		}
		if entry.TokenEnv != "" {
			if !envName.MatchString(entry.TokenEnv) {
				return Config{}, fmt.Errorf("invalid token_env for %q", entry.Name)
			}
			entry.token = lookupEnv(entry.TokenEnv)
			if !bearer.MatchString(entry.token) {
				return Config{}, fmt.Errorf("set %s to a valid Bearer token for %q", entry.TokenEnv, entry.Name)
			}
		}
	}
	return config, nil
}

func ReadConfig(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer file.Close()
	return LoadConfig(file, os.Getenv)
}

package plugin

import (
	"context"
	"runtime"
	"strconv"

	"omny.dev/agent/internal/version"
)

// AgentPlugin реализует ключи agent.*.
type AgentPlugin struct {
	hostname string
}

func NewAgentPlugin() *AgentPlugin {
	hostname, _ := sysHostname()
	return &AgentPlugin{hostname: hostname}
}

func (p *AgentPlugin) Keys() []string {
	return []string{"agent.ping", "agent.version", "agent.hostname"}
}

func (p *AgentPlugin) Execute(ctx context.Context, key string, _ []string) (string, error) {
	switch key {
	case "agent.ping":
		return "1", nil
	case "agent.version":
		return version.Version, nil
	case "agent.hostname":
		return p.hostname, nil
	}
	return "", ErrUnsupported
}

// SystemPlugin реализует ключи system.*.
type SystemPlugin struct {
	cpuUtil  func(context.Context) (float64, error)
	hostname string
}

func NewSystemPlugin(ctx context.Context) *SystemPlugin {
	hostname, _ := sysHostname()
	return &SystemPlugin{hostname: hostname, cpuUtil: newCPUUtil(ctx)}
}

func (p *SystemPlugin) Keys() []string {
	return []string{"system.hostname", "system.uname", "system.uptime", "system.cpu.count", "system.cpu.util"}
}

func (p *SystemPlugin) Execute(ctx context.Context, key string, _ []string) (string, error) {
	switch key {
	case "system.hostname":
		return p.hostname, nil
	case "system.uname":
		return runtime.GOOS + " " + runtime.GOARCH, nil
	case "system.uptime":
		sec, err := sysUptime()
		if err != nil {
			return "", err
		}
		return itoa(sec), nil
	case "system.cpu.count":
		return itoa(int64(runtime.NumCPU())), nil
	case "system.cpu.util":
		util, err := p.cpuUtil(ctx)
		if err != nil {
			return "", err
		}
		return strconv.FormatFloat(util, 'f', 2, 64), nil
	}
	return "", ErrUnsupported
}

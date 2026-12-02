// Package doctor checks, before a run, that everything relay depends on is
// in place: the repository, every configured agent, and the gates. It never
// sends a prompt, so it costs nothing to run. Each problem comes with the
// command or setting that fixes it.
package doctor

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	awscfg "github.com/aws/aws-sdk-go-v2/config"

	"github.com/chasehammett/relay/internal/config"
)

// Status of one check.
type Status string

const (
	OK   Status = "ok"
	Warn Status = "warn"
	Fail Status = "fail"
)

// Check is one finding.
type Check struct {
	Name   string
	Status Status
	Detail string
	Fix    string // what to do about it; empty when OK
}

// Env is what the checks touch outside relay, replaceable in tests.
type Env struct {
	LookPath  func(string) (string, error)
	Getenv    func(string) string
	HTTP      *http.Client
	AWSCreds  func(ctx context.Context, region, profile string) error
	GitConfig func(ctx context.Context, dir, key string) string
}

// DefaultEnv uses the real system.
func DefaultEnv() Env {
	return Env{
		LookPath: exec.LookPath,
		Getenv:   os.Getenv,
		HTTP:     &http.Client{Timeout: 5 * time.Second},
		AWSCreds: awsCredentials,
		GitConfig: func(ctx context.Context, dir, key string) string {
			out, _ := exec.CommandContext(ctx, "git", "-C", dir, "config", "--get", key).Output()
			return strings.TrimSpace(string(out))
		},
	}
}

// Run performs every check. It never returns early, so one report shows all
// problems at once.
func Run(ctx context.Context, cfg *config.Config, repoDir string, env Env) []Check {
	var out []Check
	out = append(out, checkRepo(ctx, repoDir, env)...)
	used := usedAgents(cfg)
	names := make([]string, 0, len(cfg.Agents))
	for n := range cfg.Agents {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if !used[n] {
			out = append(out, Check{Name: "agent " + n, Status: Warn, Detail: "configured but not used by any role, pool, route or fallback",
				Fix: "remove it from agents, or reference it in roles or routing"})
			continue
		}
		out = append(out, checkAgent(ctx, n, cfg.Agents[n], env))
	}
	out = append(out, checkGates(cfg, env)...)
	if cfg.BudgetUSD == 0 && usesAPI(cfg) {
		out = append(out, Check{Name: "budget", Status: Warn, Detail: "no budget_usd set; API spend is unlimited",
			Fix: `add "budget_usd": 10 (or your limit) to relay.json`})
	}
	return out
}

// Failed reports whether any check failed.
func Failed(cs []Check) bool {
	for _, c := range cs {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

func usedAgents(c *config.Config) map[string]bool {
	used := map[string]bool{}
	for _, n := range []string{c.Roles.Planner, c.Roles.Worker, c.Roles.Escalation, c.Roles.Verifier} {
		used[n] = true
	}
	for _, n := range c.Routing.Pool {
		used[n] = true
	}
	for _, n := range c.Routing.ByDifficulty {
		used[n] = true
	}
	for from, to := range c.Resilience.Fallbacks {
		used[from], used[to] = true, true
	}
	return used
}

func usesAPI(c *config.Config) bool {
	for _, a := range c.Agents {
		if a.Type == "bedrock" || a.Type == "openai" {
			return true
		}
	}
	return false
}

func checkRepo(ctx context.Context, dir string, env Env) []Check {
	git := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
		return strings.TrimSpace(string(out)), err
	}
	if _, err := git("rev-parse", "--show-toplevel"); err != nil {
		return []Check{{Name: "repository", Status: Fail, Detail: dir + " is not a git repository", Fix: "run relay inside a git repository, or pass -C <repo>"}}
	}
	if _, err := git("rev-parse", "HEAD"); err != nil {
		return []Check{{Name: "repository", Status: Fail, Detail: "the repository has no commits", Fix: "make an initial commit"}}
	}
	out := []Check{{Name: "repository", Status: OK, Detail: "git repository with commits"}}
	if st, _ := git("status", "--porcelain", "--untracked-files=no"); st != "" {
		out = append(out, Check{Name: "working tree", Status: Fail, Detail: "uncommitted changes; relay starts from HEAD and refuses a dirty tree",
			Fix: "commit or stash your changes"})
	} else {
		out = append(out, Check{Name: "working tree", Status: OK, Detail: "clean"})
	}
	if env.GitConfig(ctx, dir, "user.name") == "" || env.GitConfig(ctx, dir, "user.email") == "" {
		out = append(out, Check{Name: "git identity", Status: Fail, Detail: "user.name or user.email is not set; relay commits as you",
			Fix: `git config --global user.name "Your Name" && git config --global user.email you@example.com`})
	} else {
		out = append(out, Check{Name: "git identity", Status: OK, Detail: env.GitConfig(ctx, dir, "user.name")})
	}
	return out
}

func placeholder(s string) bool {
	return s == "" || strings.ContainsAny(s, "<>") || strings.Contains(s, "PASTE_")
}

func checkAgent(ctx context.Context, name string, a config.AgentSpec, env Env) Check {
	c := Check{Name: "agent " + name + " (" + a.Type + ")"}
	switch a.Type {
	case "cli":
		path, err := env.LookPath(a.Command[0])
		if err != nil {
			c.Status, c.Detail, c.Fix = Fail, fmt.Sprintf("%q is not installed or not on PATH", a.Command[0]),
				"install it, or put its full path in the command"
			return c
		}
		c.Status, c.Detail = OK, path
	case "bedrock":
		if placeholder(a.ModelID) {
			c.Status, c.Detail, c.Fix = Fail, "model_id is still a placeholder", "copy the model or inference profile ID from the Bedrock console into model_id"
			return c
		}
		if strings.HasPrefix(a.ModelID, "amazon.ergo-") {
			c.Status, c.Detail, c.Fix = Fail, "Ergo is served only through cross-Region inference profiles",
				"use global."+a.ModelID+" (or us."+a.ModelID+" to stay in the US)"
			return c
		}
		if err := env.AWSCreds(ctx, a.Region, a.Profile); err != nil {
			c.Status, c.Detail, c.Fix = Fail, "no usable AWS credentials: "+firstLine(err.Error()),
				"run `aws sso login` (or `aws configure`), or set AWS_PROFILE"
			return c
		}
		c.Status, c.Detail = OK, "credentials found; model "+a.ModelID
	case "openai":
		return checkOpenAI(ctx, c, a, env)
	}
	return c
}

func checkOpenAI(ctx context.Context, c Check, a config.AgentSpec, env Env) Check {
	if placeholder(a.ModelID) {
		c.Status, c.Detail, c.Fix = Fail, "model_id is still a placeholder", "set model_id to a model your provider serves"
		return c
	}
	base := a.BaseURL
	if base == "" {
		base = config.DefaultOpenAIURL
	}
	keyEnv := a.APIKeyEnv
	if keyEnv == "" && base == config.DefaultOpenAIURL {
		keyEnv = "OPENAI_API_KEY"
	}
	key := ""
	if keyEnv != "" {
		if key = env.Getenv(keyEnv); key == "" {
			c.Status, c.Detail, c.Fix = Fail, keyEnv+" is not set", "export "+keyEnv+"=<your key>"
			return c
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/models", nil)
	if err != nil {
		c.Status, c.Detail, c.Fix = Fail, "bad base_url: "+err.Error(), "fix base_url"
		return c
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := env.HTTP.Do(req)
	if err != nil {
		c.Status, c.Detail, c.Fix = Fail, "cannot reach "+base+": "+firstLine(err.Error()),
			"check base_url; for a local server, make sure it is running"
		return c
	}
	_ = resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		c.Status, c.Detail, c.Fix = Fail, fmt.Sprintf("%s rejected the key (HTTP %d)", base, resp.StatusCode), "check the key in "+keyEnv
	case resp.StatusCode/100 == 2:
		c.Status, c.Detail = OK, base+" reachable; model "+a.ModelID
	default:
		c.Status, c.Detail = Warn, fmt.Sprintf("%s answered HTTP %d to a model listing; some providers don't offer one", base, resp.StatusCode)
		c.Fix = "if runs fail, check base_url and model_id"
	}
	return c
}

// shellBuiltins are fine as a gate's first word even though they are not files.
var shellBuiltins = map[string]bool{"test": true, "[": true, "true": true, "false": true, "cd": true, "echo": true, "!": true}

func checkGates(c *config.Config, env Env) []Check {
	if len(c.Gates) == 0 {
		return []Check{{Name: "gates", Status: Warn, Detail: "no gates configured; nothing objective decides whether work passes",
			Fix: `add your build and test commands, e.g. {"name": "test", "run": "go test ./..."}`}}
	}
	var out []Check
	for _, g := range c.Gates {
		fields := strings.Fields(g.Run)
		ch := Check{Name: "gate " + g.Name, Status: OK, Detail: g.Run}
		if len(fields) > 0 && !shellBuiltins[fields[0]] {
			if _, err := env.LookPath(fields[0]); err != nil {
				ch.Status, ch.Detail, ch.Fix = Warn, fmt.Sprintf("%q is not on PATH here", fields[0]), "install it, or the gate will fail every attempt"
			}
		}
		out = append(out, ch)
	}
	return out
}

func awsCredentials(ctx context.Context, region, profile string) error {
	var opts []func(*awscfg.LoadOptions) error
	if region != "" {
		opts = append(opts, awscfg.WithRegion(region))
	}
	if profile != "" {
		opts = append(opts, awscfg.WithSharedConfigProfile(profile))
	}
	cfg, err := awscfg.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err = cfg.Credentials.Retrieve(ctx)
	return err
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// Format renders the checks as an aligned table with fixes underneath.
func Format(cs []Check) string {
	var b strings.Builder
	mark := map[Status]string{OK: "ok  ", Warn: "warn", Fail: "FAIL"}
	for _, c := range cs {
		fmt.Fprintf(&b, "%s  %-34s %s\n", mark[c.Status], c.Name, c.Detail)
		if c.Fix != "" {
			fmt.Fprintf(&b, "      %-34s fix: %s\n", "", c.Fix)
		}
	}
	return b.String()
}

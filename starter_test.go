package niflheim

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ouroboric-dev/gungnir/schema"
	"github.com/ouroboric-dev/gungnir/starter"
	"go.yaml.in/yaml/v3"
)

// The starter templates render a product's root files (change product-starter-files). These tests render them with
// a fixture model, Example Studio: its services are this pack's own, folded by starter.NewService as Odin folds them,
// and its two leaves (a Go API, and a web app that consumes it) fill every list a template ranges over.

const (
	starterDir  = "templates/starter"
	apiDevImage = "docker.io/library/golang:1.26.7-bookworm@sha256:e8c859f5632dcfde7b32d2012b4351728f6437930887c2f6a91ea242459e5514"
	webDevImage = "docker.io/library/node@sha256:efd0ab5780c2d9ab1f0f869571a00d5edb17793bff4cce4a2792e3eb0ffc7562"
	// The API's lint holds a $ and quotes, as the Go realm's does: the Makefile must pass it to the leaf's shell as
	// it is.
	apiLint    = `test -z "$(gofmt -l .)" && go vet ./...`
	apiTest    = "go test -race ./..."
	webLint    = "npm ci && npm run lint && npm run typecheck"
	webTest    = "npm ci && npm test"
	requireEnv = ":?run make up, which writes .env}"
)

var digestRE = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

func exampleStudio(t *testing.T) starter.Model {
	t.Helper()
	p := loadPack(t)
	m := starter.Model{Project: "Example Studio", ComposeVersion: p.ComposeVersion}
	secrets := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(p.Services)) {
		s := starter.NewService(name, p.Services[name])
		m.Services = append(m.Services, s)
		for _, k := range s.Secrets {
			secrets[k] = true
		}
	}
	m.Secrets = slices.Sorted(maps.Keys(secrets))

	secret := schema.PackSetting{Secret: true}
	value := func(v string) schema.PackSetting { return schema.PackSetting{Value: v} }
	pgPort, s3Port := p.Services["postgres"].Ports[0], p.Services["s3"].Ports[0]
	dbURL := schema.PackSetting{Need: "postgres", Format: "postgres://postgres@{host}:{port}/app?sslmode=disable"}
	s3URL := schema.PackSetting{Need: "s3", Format: "http://{host}:{port}"}
	apiURL := schema.PackSetting{Consumes: "api", Format: "http://{host}:{port}"}
	m.Leaves = []starter.Leaf{
		{
			Dir: "repos/api", Service: "api", Realm: "helheim-go", Port: 8080, Image: apiDevImage,
			Lint: apiLint, Test: apiTest, Needs: []string{"postgres", "s3"},
			Settings: []starter.Setting{
				starter.NewSetting("DATABASE_URL", dbURL, "postgres", pgPort),
				starter.NewSetting("DATA_DIR", value("/data"), "", 0),
				starter.NewSetting("PORT", value("8080"), "", 0),
				starter.NewSetting("S3_ACCESS_KEY_ID", secret, "", 0),
				starter.NewSetting("S3_BUCKET", value("ygg-store"), "", 0),
				starter.NewSetting("S3_ENDPOINT", s3URL, "s3", s3Port),
				starter.NewSetting("S3_REGION", value("us-east-1"), "", 0),
				starter.NewSetting("S3_SECRET_ACCESS_KEY", secret, "", 0),
			},
		},
		{
			Dir: "repos/web", Service: "web", Realm: "midgard-react", Port: 3000, HostPort: 3000, Image: webDevImage,
			Lint: webLint, Test: webTest, Needs: []string{"s3"},
			Consumes: []starter.LeafRef{{Dir: "repos/api", Service: "api"}},
			Settings: []starter.Setting{
				starter.NewSetting("API_URL", apiURL, "api", 8080),
				starter.NewSetting("HOST", value("0.0.0.0"), "", 0),
				starter.NewSetting("PORT", value("3000"), "", 0),
				starter.NewSetting("S3_BUCKET", value("ygg-store"), "", 0),
				starter.NewSetting("S3_ENDPOINT", s3URL, "s3", s3Port),
			},
		},
	}
	if err := m.Check(); err != nil {
		t.Fatalf("the fixture model is not valid: %v", err)
	}
	return m
}

func renderStarter(t *testing.T) (starter.Model, map[string][]byte) {
	t.Helper()
	m := exampleStudio(t)
	files, err := starter.Render(os.DirFS(starterDir), m)
	if err != nil {
		t.Fatalf("Render(%s) = %v", starterDir, err)
	}
	return m, files
}

// The fixture must fill every list a template ranges over: Render cannot see a wrong field inside an empty range.
func TestTheStarterFixtureFillsEveryList(t *testing.T) {
	m := exampleStudio(t)
	var entrypoint, command, env, volumes, health, secrets bool
	for _, s := range m.Services {
		entrypoint = entrypoint || len(s.Entrypoint) > 0
		command = command || len(s.Command) > 0
		env = env || len(s.Env) > 0
		volumes = volumes || len(s.Volumes) > 0
		health = health || s.Healthcheck != nil
		secrets = secrets || len(s.Secrets) > 0
	}
	var needs, consumes, published, unpublished, secretSetting, valueSetting bool
	for _, l := range m.Leaves {
		needs = needs || len(l.Needs) > 0
		consumes = consumes || len(l.Consumes) > 0
		published = published || l.HostPort != 0
		unpublished = unpublished || l.HostPort == 0
		for _, s := range l.Settings {
			secretSetting = secretSetting || s.Secret
			valueSetting = valueSetting || !s.Secret
		}
	}
	for what, ok := range map[string]bool{
		"a service entrypoint": entrypoint, "a service command": command, "a service env": env,
		"a service volume": volumes, "a healthcheck": health, "a service secret": secrets,
		"model secrets": len(m.Secrets) > 0, "a leaf need": needs, "a consumed leaf": consumes,
		"a published leaf": published, "an unpublished leaf": unpublished,
		"a secret setting": secretSetting, "a valued setting": valueSetting,
	} {
		if !ok {
			t.Errorf("the fixture model has no %s", what)
		}
	}
}

func TestStarterRendersTheRootFiles(t *testing.T) {
	_, files := renderStarter(t)
	want := []string{".devcontainer/devcontainer.json", ".env.example", ".gitignore", "Makefile", "compose.yaml"}
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
		t.Errorf("rendered %q; want %q", got, want)
	}
	m := exampleStudio(t)
	again, err := starter.Render(os.DirFS(starterDir), m)
	if err != nil {
		t.Fatal(err)
	}
	for p, b := range files {
		if !bytes.Equal(again[p], b) {
			t.Errorf("%s differs between two renders", p)
		}
	}
}

// The .env.example template must be committed although the repo ignores .env.*.
func TestEnvExampleTemplateIsNotIgnored(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	cmd := exec.Command(git, "check-ignore", "-q", starterDir+"/.env.example.tmpl")
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		t.Errorf("git ignores %s/.env.example.tmpl; .gitignore needs its exception", starterDir)
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		// not ignored
	default:
		t.Skipf("git check-ignore could not answer: %v", err)
	}
}

type composeFile struct {
	Name     string                    `yaml:"name"`
	Services map[string]composeService `yaml:"services"`
	Volumes  map[string]map[string]any `yaml:"volumes"`
}

type composeService struct {
	Image string `yaml:"image"`
	Build *struct {
		Context    string `yaml:"context"`
		Dockerfile string `yaml:"dockerfile"`
	} `yaml:"build"`
	Entrypoint  []string          `yaml:"entrypoint"`
	Command     []string          `yaml:"command"`
	Environment map[string]string `yaml:"environment"`
	Ports       []string          `yaml:"ports"`
	Volumes     []string          `yaml:"volumes"`
	WorkingDir  string            `yaml:"working_dir"`
	Profiles    []string          `yaml:"profiles"`
	Healthcheck *struct {
		Test     []string `yaml:"test"`
		Interval string   `yaml:"interval"`
		Timeout  string   `yaml:"timeout"`
		Retries  int      `yaml:"retries"`
	} `yaml:"healthcheck"`
	DependsOn map[string]struct {
		Condition string `yaml:"condition"`
	} `yaml:"depends_on"`
	Restart string `yaml:"restart"`
}

func parseCompose(t *testing.T, b []byte) composeFile {
	t.Helper()
	var c composeFile
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		t.Fatalf("compose.yaml does not parse: %v\n%s", err, b)
	}
	return c
}

func TestStarterComposeRunsThePackImages(t *testing.T) {
	m, files := renderStarter(t)
	c := parseCompose(t, files["compose.yaml"])
	p := loadPack(t)
	for name, svc := range p.Services {
		got, ok := c.Services[name]
		if !ok {
			t.Errorf("compose.yaml has no service %s", name)
			continue
		}
		if got.Image != svc.Image {
			t.Errorf("service %s image %q; want the pack's %q", name, got.Image, svc.Image)
		}
		if got.Restart != "unless-stopped" {
			t.Errorf("service %s restart %q; want unless-stopped", name, got.Restart)
		}
	}
	for name, svc := range c.Services {
		if svc.Image != "" && !digestRE.MatchString(svc.Image) {
			t.Errorf("service %s image %q has no digest", name, svc.Image)
		}
		if svc.Image == "" && svc.Build == nil {
			t.Errorf("service %s has neither an image nor a build", name)
		}
	}
	for _, l := range m.Leaves {
		svc, ok := c.Services[l.Service]
		if !ok {
			t.Errorf("compose.yaml has no service %s for leaf %s", l.Service, l.Dir)
			continue
		}
		if svc.Image != "" || svc.Build == nil || svc.Build.Context != l.Dir || svc.Build.Dockerfile != "Containerfile" {
			t.Errorf("leaf %s: image %q, build %+v; want a build of %s/Containerfile", l.Dir, svc.Image, svc.Build, l.Dir)
		}
		if svc.Restart != "unless-stopped" {
			t.Errorf("leaf %s restart %q; want unless-stopped", l.Dir, svc.Restart)
		}
	}
	if want := len(p.Services) + len(m.Leaves) + 1; len(c.Services) != want {
		t.Errorf("compose.yaml has %d services; want the pack's, the leaves' and work, %d", len(c.Services), want)
	}
}

func TestStarterComposeHoldsTheLocalBlocks(t *testing.T) {
	_, files := renderStarter(t)
	c := parseCompose(t, files["compose.yaml"])

	pg := c.Services["postgres"]
	if !slices.Equal(pg.Volumes, []string{"postgres-data:/var/lib/postgresql"}) {
		t.Errorf("postgres volumes %q", pg.Volumes)
	}
	if pg.Healthcheck == nil || !slices.Equal(pg.Healthcheck.Test, []string{"CMD", "pg_isready", "-U", "postgres", "-d", "app"}) ||
		pg.Healthcheck.Interval != "2s" || pg.Healthcheck.Timeout != "3s" || pg.Healthcheck.Retries != 30 {
		t.Errorf("postgres healthcheck %+v", pg.Healthcheck)
	}
	if pg.Environment["POSTGRES_DB"] != "app" || pg.Environment["POSTGRES_HOST_AUTH_METHOD"] != "trust" {
		t.Errorf("postgres environment %v", pg.Environment)
	}
	if len(pg.Ports) > 0 || pg.Command != nil || pg.Entrypoint != nil {
		t.Errorf("postgres ports %q, command %q, entrypoint %q; want none", pg.Ports, pg.Command, pg.Entrypoint)
	}

	s3 := c.Services["s3"]
	if !slices.Equal(s3.Volumes, []string{"s3-data:/data"}) {
		t.Errorf("s3 volumes %q", s3.Volumes)
	}
	if !slices.Equal(s3.Entrypoint, []string{"/bin/sh", "-c"}) || len(s3.Command) != 1 {
		t.Fatalf("s3 entrypoint %q, command %q", s3.Entrypoint, s3.Command)
	}
	// compose reads $$ as a literal $: the container's shell sees the key pair's names.
	if !strings.Contains(s3.Command[0], `"$$S3_ACCESS_KEY_ID" "$$S3_SECRET_ACCESS_KEY" > /tmp/identity.json`) {
		t.Errorf("s3 command does not write the identity from the key pair with $$:\n%s", s3.Command[0])
	}
	if s3.Healthcheck == nil || s3.Healthcheck.Test[0] != "CMD-SHELL" || s3.Healthcheck.Retries != 60 {
		t.Errorf("s3 healthcheck %+v", s3.Healthcheck)
	}
	for _, want := range []string{"postgres-data", "s3-data"} {
		if _, ok := c.Volumes[want]; !ok {
			t.Errorf("compose.yaml declares no volume %s: %v", want, c.Volumes)
		}
	}

	api := c.Services["api"]
	for k, want := range map[string]string{
		"DATABASE_URL": "postgres://postgres@postgres:5432/app?sslmode=disable",
		"S3_ENDPOINT":  "http://s3:8333",
		"PORT":         "8080",
		"DATA_DIR":     "/data",
	} {
		if api.Environment[k] != want {
			t.Errorf("api %s = %q; want %q", k, api.Environment[k], want)
		}
	}
	if api.DependsOn["postgres"].Condition != "service_healthy" || api.DependsOn["s3"].Condition != "service_healthy" {
		t.Errorf("api depends_on %+v; want postgres and s3 healthy", api.DependsOn)
	}
	web := c.Services["web"]
	if web.Environment["API_URL"] != "http://api:8080" || web.DependsOn["api"].Condition != "service_started" ||
		web.DependsOn["s3"].Condition != "service_healthy" {
		t.Errorf("web environment %v, depends_on %+v", web.Environment, web.DependsOn)
	}
}

func TestStarterComposePublishesOneHostPort(t *testing.T) {
	m, files := renderStarter(t)
	c := parseCompose(t, files["compose.yaml"])
	var published []string
	for name, svc := range c.Services {
		for _, p := range svc.Ports {
			published = append(published, name+" "+p)
		}
	}
	// The override is named after the host port, never after a service: a service name may hold - or .
	if want := []string{"web ${HOST_PORT_3000:-3000}:3000"}; !slices.Equal(published, want) {
		t.Errorf("published %q; want %q", published, want)
	}
	for _, l := range m.Leaves {
		if l.HostPort == 0 && len(c.Services[l.Service].Ports) > 0 {
			t.Errorf("leaf %s has no host port and is published", l.Dir)
		}
	}
}

// Every $ in compose.yaml is a literal ($$), a required reference to a secret of .env, or a host port's override.
var composeDollarRE = regexp.MustCompile(`^(?:\$\$|\$\{([A-Z][A-Z0-9_]*):\?run make up, which writes \.env\}|\$\{HOST_PORT_[0-9]+:-[0-9]+\})`)

func TestStarterComposeReadsSecretsOnlyAsRequiredReferences(t *testing.T) {
	m, files := renderStarter(t)
	text := string(files["compose.yaml"])
	for i := 0; i < len(text); i++ {
		if text[i] != '$' {
			continue
		}
		match := composeDollarRE.FindStringSubmatch(text[i:])
		if match == nil {
			end := min(i+40, len(text))
			t.Errorf("compose.yaml has a bare $ at %q", text[i:end])
			continue
		}
		if match[1] != "" && !slices.Contains(m.Secrets, match[1]) {
			t.Errorf("compose.yaml reads ${%s}, which is not a secret of the model", match[1])
		}
		i += len(match[0]) - 1
	}
	c := parseCompose(t, files["compose.yaml"])
	readers := 0
	for name, svc := range c.Services {
		for k, v := range svc.Environment {
			if slices.Contains(m.Secrets, k) {
				readers++
				if want := "${" + k + requireEnv; v != want {
					t.Errorf("service %s reads %s as %q; want %q", name, k, v, want)
				}
			}
		}
	}
	if readers != 4 { // s3 and api, each both keys
		t.Errorf("%d services' variables read a secret; want 4 (s3 and api, both keys)", readers)
	}
}

func TestStarterEnvExampleHoldsPlaceholdersOnly(t *testing.T) {
	m, files := renderStarter(t)
	var names []string
	looksReal := regexp.MustCompile(`[0-9a-fA-F]{16,}|[A-Za-z0-9+/=_-]{20,}`)
	for line := range strings.Lines(string(files[".env.example"])) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, val, ok := strings.Cut(line, "=")
		if !ok {
			t.Errorf(".env.example line %q is no NAME=value", line)
			continue
		}
		names = append(names, name)
		if val != "change-me" || looksReal.MatchString(val) {
			t.Errorf(".env.example %s = %q; want the placeholder change-me", name, val)
		}
	}
	if !slices.Equal(names, m.Secrets) {
		t.Errorf(".env.example names %q; want the secrets %q", names, m.Secrets)
	}
}

func TestStarterGitignoreHoldsEnvAndData(t *testing.T) {
	_, files := renderStarter(t)
	var lines []string
	for line := range strings.Lines(string(files[".gitignore"])) {
		lines = append(lines, strings.TrimRight(line, "\n"))
	}
	for _, want := range []string{".env", ".data/"} {
		if !slices.Contains(lines, want) {
			t.Errorf(".gitignore lacks the line %q:\n%s", want, files[".gitignore"])
		}
	}
}

func TestStarterDevContainerUsesTheRootCompose(t *testing.T) {
	m, files := renderStarter(t)
	var dc struct {
		Name              string   `json:"name"`
		DockerComposeFile []string `json:"dockerComposeFile"`
		Service           string   `json:"service"`
		RunServices       []string `json:"runServices"`
		WorkspaceFolder   string   `json:"workspaceFolder"`
		ShutdownAction    string   `json:"shutdownAction"`
	}
	dec := json.NewDecoder(bytes.NewReader(files[".devcontainer/devcontainer.json"]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&dc); err != nil {
		t.Fatalf("devcontainer.json: %v\n%s", err, files[".devcontainer/devcontainer.json"])
	}
	if dc.Name != m.Project || !slices.Equal(dc.DockerComposeFile, []string{"../compose.yaml"}) || dc.Service != "work" ||
		dc.WorkspaceFolder != "/workspace" || dc.ShutdownAction != "stopCompose" {
		t.Errorf("devcontainer.json = %+v", dc)
	}
	if want := []string{"postgres", "s3", "work"}; !slices.Equal(dc.RunServices, want) {
		t.Errorf("runServices %q; want %q", dc.RunServices, want)
	}
	// The work service: the first leaf's dev image, the umbrella mounted, started only when named (the dev
	// container names it; make up does not).
	work := parseCompose(t, files["compose.yaml"]).Services["work"]
	if work.Image != m.Leaves[0].Image || !slices.Equal(work.Volumes, []string{".:/workspace"}) ||
		work.WorkingDir != "/workspace" || !slices.Equal(work.Profiles, []string{"dev"}) ||
		!slices.Equal(work.Command, []string{"sleep", "infinity"}) || len(work.Ports) > 0 {
		t.Errorf("work service = %+v", work)
	}
}

// makeRules reads the rules of a Makefile: each target with its prerequisites, in order. It skips variable
// assignments and the recipe lines.
func makeRules(text string) (order []string, prereqs map[string][]string) {
	prereqs = map[string][]string{}
	rule := regexp.MustCompile(`^([^\s#:=][^:=]*?)\s*:([^=].*)?$`)
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\n")
		m := rule.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		deps, _, _ := strings.Cut(m[2], "##")
		for _, target := range strings.Fields(m[1]) {
			order = append(order, target)
			prereqs[target] = append(prereqs[target], strings.Fields(deps)...)
		}
	}
	return order, prereqs
}

func TestStarterMakefileHasTheTargets(t *testing.T) {
	m, files := renderStarter(t)
	text := string(files["Makefile"])
	order, prereqs := makeRules(text)
	for _, want := range []string{"help", "up", "down", "logs", "ps", "test", "lint", "check", "reset-volumes", ".env"} {
		if _, ok := prereqs[want]; !ok {
			t.Errorf("the Makefile has no target %s", want)
		}
	}
	// make's default goal is its first target that does not start with a dot; .DEFAULT_GOAL says so too.
	first := slices.IndexFunc(order, func(s string) bool { return !strings.HasPrefix(s, ".") })
	if first < 0 || order[first] != "help" || !strings.Contains(text, "\n.DEFAULT_GOAL := help\n") {
		t.Errorf("help is not the default goal: the rules are %q", order)
	}
	if !slices.Contains(prereqs["up"], ".env") {
		t.Errorf("up does not depend on .env: %q", prereqs["up"])
	}
	if !slices.Equal(prereqs["check"], []string{"lint", "test"}) {
		t.Errorf("check needs %q; want lint, then test", prereqs["check"])
	}
	// -include host.mk comes after the rendered targets: a product's own host targets live there.
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if last := lines[len(lines)-1]; last != "-include host.mk" {
		t.Errorf("the Makefile's last line is %q; want -include host.mk", last)
	}
	for _, l := range m.Leaves {
		for _, cmd := range []string{l.Lint, l.Test} {
			want := `$(ENGINE) run --rm -v "$(CURDIR)/` + l.Dir + `:/work" -w /work ` + l.Image + ` sh -c ` +
				strings.ReplaceAll(`'`+strings.ReplaceAll(cmd, `'`, `'\''`)+`'`, "$", "$$")
			if !strings.Contains(text, "\t"+want+"\n") {
				t.Errorf("the Makefile does not run %q for %s in its dev image; want the line\n%s", cmd, l.Dir, want)
			}
		}
	}
	if !strings.Contains(text, m.ComposeVersion) {
		t.Errorf("the Makefile does not name the compose version %s", m.ComposeVersion)
	}
}

// The tests below run the rendered Makefile with make itself, against a fake compose program, a fake engine and a
// fake git: no engine is needed.

type product struct {
	dir, log string
	env      []string
}

func newProduct(t *testing.T) *product {
	t.Helper()
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("no make")
	}
	_, files := renderStarter(t)
	dir := t.TempDir()
	for p, b := range files {
		path := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	fakes := t.TempDir()
	log := filepath.Join(fakes, "log")
	writeExec(t, filepath.Join(fakes, "compose"), `#!/bin/sh
echo "compose $*" >> "$FAKE_LOG"
if [ "$1 $2" = "version --short" ]; then [ -n "$FAKE_VERSION" ] && echo "$FAKE_VERSION"; fi
exit 0
`)
	writeExec(t, filepath.Join(fakes, "engine"), `#!/bin/sh
{ echo "engine"; printf '%s\n' "$@"; echo "."; } >> "$FAKE_LOG"
`)
	writeExec(t, filepath.Join(fakes, "bin", "git"), `#!/bin/sh
echo "git $*" >> "$FAKE_LOG"
if [ "$*" = "submodule status" ] && [ ! -f "$FAKE_LOG.fetched" ]; then
  printf -- '-0000000000000000000000000000000000000000 repos/api\n-0000000000000000000000000000000000000000 repos/web\n'
fi
if [ "$*" = "submodule update --init" ]; then : > "$FAKE_LOG.fetched"; fi
exit 0
`)
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "MAKE") || name == "COMPOSE" || name == "ENGINE" || name == "CONFIRM" || name == "PATH" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "PATH="+filepath.Join(fakes, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_LOG="+log, "FAKE_VERSION="+composeVersion)
	return &product{dir: dir, log: log, env: env}
}

func (p *product) make(t *testing.T, extraEnv []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("make", append([]string{"--no-print-directory", "COMPOSE=" + filepath.Join(filepath.Dir(p.log), "compose"),
		"ENGINE=" + filepath.Join(filepath.Dir(p.log), "engine")}, args...)...)
	cmd.Dir = p.dir
	cmd.Env = append(slices.Clone(p.env), extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (p *product) takeLog(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(p.log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.log, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestStarterMakeDefaultGoalIsHelp(t *testing.T) {
	p := newProduct(t)
	out, err := p.make(t, nil)
	if err != nil {
		t.Fatalf("make: %v\n%s", err, out)
	}
	for _, target := range []string{"up", "down", "logs", "ps", "test", "lint", "check", "reset-volumes"} {
		if !regexp.MustCompile(`(?m)^  make ` + regexp.QuoteMeta(target) + ` +\S`).MatchString(out) {
			t.Errorf("make (help) does not list %s:\n%s", target, out)
		}
	}
	if log := p.takeLog(t); strings.Contains(log, "compose ") || strings.Contains(log, "engine") {
		t.Errorf("make (help) ran a container program:\n%s", log)
	}
}

func TestStarterMakeUpWritesEnvOnceAndKeepsIt(t *testing.T) {
	p := newProduct(t)
	out, err := p.make(t, nil, "up")
	if err != nil {
		t.Fatalf("make up: %v\n%s", err, out)
	}
	env, err := os.ReadFile(filepath.Join(p.dir, ".env"))
	if err != nil {
		t.Fatalf("make up wrote no .env: %v\n%s", err, out)
	}
	if st, _ := os.Stat(filepath.Join(p.dir, ".env")); st.Mode().Perm() != 0o600 {
		t.Errorf(".env mode %v; want 0600", st.Mode().Perm())
	}
	keys := map[string]string{}
	for line := range strings.Lines(string(env)) {
		if name, val, ok := strings.Cut(strings.TrimSpace(line), "="); ok && !strings.HasPrefix(name, "#") {
			keys[name] = val
		}
	}
	m := exampleStudio(t)
	if got := slices.Sorted(maps.Keys(keys)); !slices.Equal(got, m.Secrets) {
		t.Errorf(".env holds %q; want the secrets %q", got, m.Secrets)
	}
	for name, val := range keys {
		if !regexp.MustCompile(`^[0-9a-f]{40,}$`).MatchString(val) {
			t.Errorf(".env %s is not a random hex key of 20 bytes or more", name)
		}
		if strings.Contains(out, val) {
			t.Errorf("make up printed the key %s", name)
		}
	}
	if keys["S3_ACCESS_KEY_ID"] == keys["S3_SECRET_ACCESS_KEY"] {
		t.Error("the two keys are the same")
	}
	log := p.takeLog(t)
	for _, want := range []string{"compose version --short", "git submodule update --init", "compose up -d --build"} {
		if !strings.Contains(log, want) {
			t.Errorf("make up did not run %q:\n%s", want, log)
		}
	}
	if !strings.Contains(out, "wrote .env") || !strings.Contains(out, composeVersion) {
		t.Errorf("make up said:\n%s\nwant it to say it wrote .env and which compose it uses", out)
	}

	// A second run keeps .env as it is and fetches nothing.
	out, err = p.make(t, nil, "up")
	if err != nil {
		t.Fatalf("make up again: %v\n%s", err, out)
	}
	again, _ := os.ReadFile(filepath.Join(p.dir, ".env"))
	if !bytes.Equal(again, env) || strings.Contains(out, "wrote .env") {
		t.Errorf("a second make up changed .env:\n%s", out)
	}
	if log := p.takeLog(t); strings.Contains(log, "submodule update") || !strings.Contains(log, "compose up -d --build") {
		t.Errorf("a second make up ran:\n%s", log)
	}
}

// A .env from before a secret was added gets that secret appended, and nothing else changes; a complete .env is
// never touched. make up never prints a value.
func TestStarterMakeUpAddsTheSecretsEnvLacks(t *testing.T) {
	for _, tc := range []struct{ name, env string }{
		{"ends in a newline", "# my notes\nS3_ACCESS_KEY_ID=kept-access-value-1\nHOST_PORT_3000=3001\n"},
		{"ends without a newline", "S3_ACCESS_KEY_ID=kept-access-value-2\nHOST_PORT_3000=3001"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProduct(t)
			path := filepath.Join(p.dir, ".env")
			if err := os.WriteFile(path, []byte(tc.env), 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := p.make(t, nil, "up")
			if err != nil {
				t.Fatalf("make up: %v\n%s", err, out)
			}
			got, _ := os.ReadFile(path)
			kept := tc.env
			if !strings.HasSuffix(kept, "\n") {
				kept += "\n"
			}
			added, ok := strings.CutPrefix(string(got), kept)
			if !ok {
				t.Fatalf("make up changed the lines .env had:\nbefore:\n%s\nafter:\n%s", tc.env, got)
			}
			if !regexp.MustCompile(`^S3_SECRET_ACCESS_KEY=[0-9a-f]{48}\n$`).MatchString(added) {
				t.Errorf("make up appended %q; want one random S3_SECRET_ACCESS_KEY line", added)
			}
			_, val, _ := strings.Cut(strings.TrimSpace(added), "=")
			if strings.Contains(out, val) || strings.Contains(out, "kept-access-value") {
				t.Errorf("make up printed a key:\n%s", out)
			}
			if !strings.Contains(out, "added S3_SECRET_ACCESS_KEY to .env") {
				t.Errorf("make up did not say what it added:\n%s", out)
			}
			if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
				t.Errorf(".env mode %v; want 0600", st.Mode().Perm())
			}
			// Now complete, it stays as it is.
			if out, err := p.make(t, nil, "up"); err != nil || strings.Contains(out, ".env") {
				t.Errorf("a second make up: err %v\n%s", err, out)
			}
			if again, _ := os.ReadFile(path); !bytes.Equal(again, got) {
				t.Errorf("a second make up changed .env:\n%s", again)
			}
		})
	}
}

func TestStarterMakeUpKeepsACompleteEnv(t *testing.T) {
	p := newProduct(t)
	path := filepath.Join(p.dir, ".env")
	env := "S3_SECRET_ACCESS_KEY=my-own-secret-value\n# a note\nS3_ACCESS_KEY_ID=my-own-access-value\n"
	if err := os.WriteFile(path, []byte(env), 0o640); err != nil {
		t.Fatal(err)
	}
	out, err := p.make(t, nil, "up")
	if err != nil {
		t.Fatalf("make up: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(path); string(got) != env {
		t.Errorf("make up changed a complete .env:\n%s", got)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Errorf("make up changed a complete .env's mode to %v", st.Mode().Perm())
	}
	if strings.Contains(out, "my-own") || strings.Contains(out, ".env") {
		t.Errorf("make up said:\n%s", out)
	}
}

func TestStarterMakeUpRefusesAnOldCompose(t *testing.T) {
	for _, tc := range []struct{ version, says string }{
		{"2.29.1", "2.29.1"},
		{"1.6.0", "1.6.0"},
		{"", "none"},
	} {
		t.Run("version "+tc.version, func(t *testing.T) {
			p := newProduct(t)
			out, err := p.make(t, []string{"FAKE_VERSION=" + tc.version}, "up")
			if err == nil {
				t.Fatalf("make up with compose %q passed:\n%s", tc.version, out)
			}
			if !strings.Contains(out, "Docker Compose "+composeVersion+" or later") || !strings.Contains(out, tc.says) {
				t.Errorf("make up with compose %q said:\n%s", tc.version, out)
			}
			if log := p.takeLog(t); strings.Contains(log, "compose up") {
				t.Errorf("make up started compose:\n%s", log)
			}
			if _, err := os.Stat(filepath.Join(p.dir, ".env")); err == nil {
				t.Error("make up wrote .env before it checked compose")
			}
		})
	}
	for _, newer := range []string{"2.40.10", "2.41.0", "5.8.1", "v2.40.3"} {
		p := newProduct(t)
		if out, err := p.make(t, []string{"FAKE_VERSION=" + newer}, "up"); err != nil {
			t.Errorf("make up with compose %s: %v\n%s", newer, err, out)
		}
	}
}

func TestStarterMakeResetVolumesNeedsConfirm(t *testing.T) {
	p := newProduct(t)
	if out, err := p.make(t, nil, "up"); err != nil {
		t.Fatalf("make up: %v\n%s", err, out)
	}
	p.takeLog(t)
	out, err := p.make(t, nil, "reset-volumes")
	if err == nil || !strings.Contains(out, "CONFIRM=yes") {
		t.Errorf("make reset-volumes without CONFIRM: err %v\n%s", err, out)
	}
	if log := p.takeLog(t); strings.Contains(log, "down") {
		t.Errorf("make reset-volumes without CONFIRM ran compose:\n%s", log)
	}
	if _, err := os.Stat(filepath.Join(p.dir, ".env")); err != nil {
		t.Errorf("make reset-volumes without CONFIRM removed .env")
	}
	if out, err := p.make(t, nil, "reset-volumes", "CONFIRM=yes"); err != nil {
		t.Fatalf("make reset-volumes CONFIRM=yes: %v\n%s", err, out)
	}
	if log := p.takeLog(t); !strings.Contains(log, "compose down -v") {
		t.Errorf("make reset-volumes CONFIRM=yes ran:\n%s", log)
	}
	if _, err := os.Stat(filepath.Join(p.dir, ".env")); !os.IsNotExist(err) {
		t.Errorf("make reset-volumes CONFIRM=yes kept .env")
	}
}

func TestStarterMakeRunsTheComposeTargets(t *testing.T) {
	p := newProduct(t)
	for target, want := range map[string]string{
		"down": "compose down\n", "ps": "compose ps\n", "logs": "compose logs -f\n",
	} {
		if out, err := p.make(t, nil, target); err != nil {
			t.Fatalf("make %s: %v\n%s", target, err, out)
		}
		if log := p.takeLog(t); !strings.HasSuffix(log, want) {
			t.Errorf("make %s ran:\n%s\nwant it to end with %q", target, log, want)
		}
	}
	if _, err := p.make(t, nil, "logs", "S=api"); err != nil {
		t.Fatal(err)
	}
	if log := p.takeLog(t); !strings.HasSuffix(log, "compose logs -f api\n") {
		t.Errorf("make logs S=api ran:\n%s", log)
	}
}

// engineRunRE finds one call of the fake engine in its log: "engine", each argument on its line, then ".".
var engineRunRE = regexp.MustCompile(`(?ms)^engine\n.*?\n\.\n`)

func TestStarterMakeLintAndTestRunInTheDevImages(t *testing.T) {
	p := newProduct(t)
	m := exampleStudio(t)
	for _, target := range []string{"lint", "test", "check"} {
		out, err := p.make(t, nil, target)
		if err != nil {
			t.Fatalf("make %s: %v\n%s", target, err, out)
		}
		var want []string
		for _, step := range map[string][]string{"lint": {"lint"}, "test": {"test"}, "check": {"lint", "test"}}[target] {
			for _, l := range m.Leaves {
				cmd := l.Lint
				if step == "test" {
					cmd = l.Test
				}
				want = append(want, strings.Join([]string{"engine", "run", "--rm", "-v",
					filepath.Join(p.dir, filepath.FromSlash(l.Dir)) + ":/work", "-w", "/work", l.Image, "sh", "-c", cmd, "."}, "\n"))
			}
		}
		var runs []string
		for _, block := range engineRunRE.FindAllString(p.takeLog(t), -1) {
			runs = append(runs, strings.TrimSuffix(block, "\n"))
		}
		if !slices.Equal(runs, want) {
			t.Errorf("make %s ran:\n%s\nwant:\n%s", target, strings.Join(runs, "\n"), strings.Join(want, "\n"))
		}
	}
}

// With a compose program on this machine, compose itself reads the rendered file. It needs no engine.
func TestStarterComposeConfig(t *testing.T) {
	// A compose program counts when it reads a file of one service: a docker CLI can fail before it reads any.
	probe := t.TempDir()
	if err := os.WriteFile(filepath.Join(probe, "compose.yaml"), []byte("services:\n  a:\n    image: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var compose []string
	for _, c := range [][]string{{"docker", "compose"}, {"podman", "compose"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.Command(c[0], append(c[1:], "config")...)
		cmd.Dir = probe
		if cmd.Run() == nil {
			compose = c
			break
		}
	}
	if compose == nil {
		t.Skip("no docker compose or podman compose that reads a compose file here")
	}
	t.Logf("checking with %s", strings.Join(compose, " "))
	m, files := renderStarter(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), files["compose.yaml"], 0o644); err != nil {
		t.Fatal(err)
	}
	for _, l := range m.Leaves {
		writeExec(t, filepath.Join(dir, filepath.FromSlash(l.Dir), "Containerfile"), "FROM scratch\n")
	}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(m.Secrets, name) && !strings.HasPrefix(name, "HOST_PORT_") && !strings.HasPrefix(name, "COMPOSE_") {
			env = append(env, kv)
		}
	}
	config := func() (string, error) {
		cmd := exec.Command(compose[0], append(compose[1:], "config")...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// With no .env, compose stops and says how to make one.
	if out, err := config(); err == nil || !strings.Contains(out, "run make up, which writes .env") {
		t.Errorf("%s config with no .env: err %v\n%s", strings.Join(compose, " "), err, out)
	}
	var dotenv strings.Builder
	for _, s := range m.Secrets {
		dotenv.WriteString(s + "=test-" + strings.ToLower(s) + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(dotenv.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := config()
	if err != nil {
		t.Fatalf("%s config: %v\n%s", strings.Join(compose, " "), err, out)
	}
	// compose read the keys from .env. (Docker Compose writes a literal $ back as $$, so the output is no test of it.)
	for _, want := range []string{"test-s3_access_key_id", "test-s3_secret_access_key", "postgres-data", "s3-data"} {
		if !strings.Contains(out, want) {
			t.Errorf("%s config lacks %q:\n%s", strings.Join(compose, " "), want, out)
		}
	}
}

// A service is in the product only when a leaf needs it. A product that is only a web app (a standalone web leaf
// needs none) starts one service, with no database, no store and no volume; `make up` starts nothing else.
func TestStarterComposeHoldsOnlyTheServicesALeafNeeds(t *testing.T) {
	render := func(t *testing.T, leaves ...starter.Leaf) composeFile {
		t.Helper()
		m := exampleStudio(t)
		m.Leaves = leaves
		if err := m.Check(); err != nil {
			t.Fatalf("the model is not valid: %v", err)
		}
		files, err := starter.Render(os.DirFS(starterDir), m)
		if err != nil {
			t.Fatal(err)
		}
		return parseCompose(t, files["compose.yaml"])
	}
	web := starter.Leaf{Dir: "repos/web", Service: "web", Realm: "midgard-react", Port: 3000, HostPort: 3000, Image: webDevImage,
		Lint: webLint, Test: webTest, Settings: []starter.Setting{starter.NewSetting("PORT", schema.PackSetting{Value: "3000"}, "", 0)}}
	t.Run("no need", func(t *testing.T) {
		c := render(t, web)
		if got := slices.Sorted(maps.Keys(c.Services)); !slices.Equal(got, []string{"web", "work"}) {
			t.Errorf("services %v, want web and work", got)
		}
		if len(c.Volumes) != 0 || len(c.Services["web"].DependsOn) != 0 {
			t.Errorf("volumes %v, depends_on %v; want none", c.Volumes, c.Services["web"].DependsOn)
		}
	})
	t.Run("one need", func(t *testing.T) {
		one := web
		one.Needs = []string{"postgres"}
		c := render(t, one)
		if got := slices.Sorted(maps.Keys(c.Services)); !slices.Equal(got, []string{"postgres", "web", "work"}) {
			t.Errorf("services %v, want postgres, web and work", got)
		}
		if got := slices.Sorted(maps.Keys(c.Volumes)); !slices.Equal(got, []string{"postgres-data"}) {
			t.Errorf("volumes %v, want postgres-data", got)
		}
	})
}

// A product with an API leaf gets the compose.yaml it got before services were chosen by need: the golden file was
// rendered by the template of niflheim-local 0.2.0 before that change. Comment lines are not compared. This is why the
// change needs no new realm version.
func TestStarterComposeOfAnAPIProductIsUnchanged(t *testing.T) {
	_, files := renderStarter(t)
	var lines []string
	for _, line := range strings.SplitAfter(string(files["compose.yaml"]), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			lines = append(lines, line)
		}
	}
	got := strings.Join(lines, "")
	const golden = "testdata/compose-api-product.yaml"
	if os.Getenv("YGG_UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("compose.yaml of the API product changed:\n%s", got)
	}
}

package niflheim

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ouroboric-dev/gungnir"
	"github.com/ouroboric-dev/gungnir/schema"
)

const seaweedFSImage = "docker.io/chrislusf/seaweedfs:4.45@sha256:fc9f76fa993ad69966ffeb2f65d0318fcae39c6f8e20cf68ef7b3a5cb97769e5"

func loadPack(t *testing.T) *schema.Pack {
	t.Helper()
	p, err := schema.LoadPack(".")
	if err != nil {
		t.Fatalf("LoadPack() = %v", err)
	}
	return p
}

func service(t *testing.T, p *schema.Pack, need string) gungnir.Service {
	t.Helper()
	svc, ok := p.Provider(need)
	if !ok {
		t.Fatalf("the pack provides no %s", need)
	}
	return svc
}

func TestThePackProvidesTheNeeds(t *testing.T) {
	p := loadPack(t)
	if p.Name != "niflheim-local" || p.Version != "0.2.0" {
		t.Errorf("name %q, version %q; want niflheim-local 0.2.0", p.Name, p.Version)
	}
	if p.Leaf != nil || p.Sandbox != nil || p.Graph != "" || len(p.Checks) > 0 {
		t.Errorf("a runtime realm has no leaf, sandbox, graph or checks: leaf %v, sandbox %v, graph %q, checks %v",
			p.Leaf, p.Sandbox, p.Graph, p.Checks)
	}
	for _, n := range gungnir.Needs {
		if _, ok := p.Provider(n.Name); !ok {
			t.Errorf("the pack does not provide %s (%s)", n.Name, n.Description)
		}
	}

	pg := service(t, p, "postgres")
	if pg.Name != "postgres" || !slices.Equal(pg.Ports, []int{5432}) ||
		pg.Env["POSTGRES_DB"] != "app" || pg.Env["POSTGRES_HOST_AUTH_METHOD"] != "trust" {
		t.Errorf("postgres service = %+v; want port 5432, POSTGRES_DB app, POSTGRES_HOST_AUTH_METHOD trust", pg)
	}
	s3 := service(t, p, "s3")
	if s3.Name != "s3" || !slices.Equal(s3.Ports, []int{8333}) || !slices.Equal(s3.Command, []string{"server", "-s3", "-dir=/data"}) {
		t.Errorf("s3 service = %+v; want port 8333 and command [server -s3 -dir=/data]", s3)
	}

	digest := regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)
	for _, svc := range p.ServiceList() {
		if !digest.MatchString(svc.Image) {
			t.Errorf("service %s image %q is not pinned by digest", svc.Name, svc.Image)
		}
	}
}

func TestPackPostgresIsEighteen(t *testing.T) {
	svc := service(t, loadPack(t), "postgres")
	if !regexp.MustCompile(`postgres:18\.\d+-\S+@sha256:[0-9a-f]{64}`).MatchString(svc.Image) {
		t.Errorf("postgres image %q; want postgres:18.x-<debian>@sha256:<digest>", svc.Image)
	}
}

func TestPackSeaweedFSIsTheGraderImages(t *testing.T) {
	if svc := service(t, loadPack(t), "s3"); svc.Image != seaweedFSImage {
		t.Errorf("s3 image %q; want the grader image's %q", svc.Image, seaweedFSImage)
	}
}

// The compose version the root files need: the newest Docker Compose 2.x at least two weeks old when it was chosen
// (2026-12-13). The founder confirms it at the pull request; change it here and in pack.yaml together.
const composeVersion = "2.40.3"

func TestPackNamesTheComposeVersion(t *testing.T) {
	if got := loadPack(t).ComposeVersion; got != composeVersion {
		t.Errorf("compose_version = %q; want %q", got, composeVersion)
	}
}

// The local blocks reproduce the client gallery's hand-made services, at the pack's own images.
func TestPackPostgresRunsLocally(t *testing.T) {
	local := loadPack(t).Services["postgres"].Local
	if local == nil {
		t.Fatal("postgres has no local block")
	}
	// Postgres 18 keeps its data under /var/lib/postgresql/18/docker: the volume mounts at the parent.
	if want := []schema.PackVolume{{Name: "postgres-data", Path: "/var/lib/postgresql"}}; !slices.Equal(local.Volumes, want) {
		t.Errorf("postgres local volumes = %+v; want %+v", local.Volumes, want)
	}
	h := local.Healthcheck
	if h == nil || !slices.Equal(h.Test, []string{"CMD", "pg_isready", "-U", "postgres", "-d", "app"}) ||
		h.Interval != "2s" || h.Timeout != "3s" || h.Retries != 30 {
		t.Errorf("postgres healthcheck = %+v; want pg_isready -U postgres -d app, every 2s, timeout 3s, 30 retries", h)
	}
	if len(local.Secrets) > 0 || len(local.Command) > 0 || len(local.Entrypoint) > 0 {
		t.Errorf("postgres local block = %+v; want no secrets, command or entrypoint", local)
	}
}

func TestPackSeaweedFSRunsLocally(t *testing.T) {
	p := loadPack(t)
	local := p.Services["s3"].Local
	if local == nil {
		t.Fatal("s3 has no local block")
	}
	if want := []schema.PackVolume{{Name: "s3-data", Path: "/data"}}; !slices.Equal(local.Volumes, want) {
		t.Errorf("s3 local volumes = %+v; want %+v", local.Volumes, want)
	}
	secrets := []string{"S3_ACCESS_KEY_ID", "S3_SECRET_ACCESS_KEY"}
	if !slices.Equal(local.Secrets, secrets) {
		t.Errorf("s3 local secrets = %q; want %q", local.Secrets, secrets)
	}
	for _, s := range secrets {
		if local.Env[s] != "${"+s+"}" {
			t.Errorf("s3 local env %s = %q; want ${%s}", s, local.Env[s], s)
		}
	}
	if !slices.Equal(local.Entrypoint, []string{"/bin/sh", "-c"}) || len(local.Command) != 1 {
		t.Fatalf("s3 entrypoint %q, command %q; want /bin/sh -c and one script", local.Entrypoint, local.Command)
	}
	// The identity file is written from the key pair at each start, inside the container only, and the flags are
	// the product start's (templates/product/start.sh).
	script := local.Command[0]
	for _, want := range []string{
		"umask 077", `"$S3_ACCESS_KEY_ID" "$S3_SECRET_ACCESS_KEY" > /tmp/identity.json`,
		`"actions":["Admin","Read","Write","List","Tagging"]`,
		"exec weed server -s3 ", "-dir=/data", "-s3.config=/tmp/identity.json", "-s3.port=8333",
		"-s3.port.iceberg=0", "-master.port=9333", "-volume.port=8081", "-filer.port=8888",
		"-master.volumeSizeLimitMB=256", "-volume.preStopSeconds=1",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("s3 local command lacks %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "$$") {
		t.Errorf("s3 local command holds $$; the pack holds the shell's own text and the template escapes it:\n%s", script)
	}
	// Ready when S3 answers and the master can place volumes, as the product start waits for.
	h := local.Healthcheck
	if h == nil || len(h.Test) != 2 || h.Test[0] != "CMD-SHELL" ||
		!strings.Contains(h.Test[1], "nc -z 127.0.0.1 8333") || !strings.Contains(h.Test[1], "http://127.0.0.1:9333/dir/status") ||
		!strings.Contains(h.Test[1], `"Max": *[1-9]`) || h.Interval != "2s" || h.Timeout != "3s" || h.Retries != 60 {
		t.Errorf("s3 healthcheck = %+v; want CMD-SHELL on S3's port and the master's volume count, every 2s, 60 retries", h)
	}
	// The sandbox's service does not change: its command is still the pack's own.
	if s3 := service(t, p, "s3"); !slices.Equal(s3.Command, []string{"server", "-s3", "-dir=/data"}) {
		t.Errorf("s3 sandbox command = %q; want it unchanged", s3.Command)
	}
}

func TestPackNamesTheProductStart(t *testing.T) {
	p := loadPack(t)
	if p.Product == nil || p.Product.Start != "templates/product/start.sh" {
		t.Fatalf("pack product = %+v; want start templates/product/start.sh", p.Product)
	}
	st, err := os.Stat(filepath.Join(".", p.Product.Start))
	if err != nil {
		t.Fatal(err)
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
		t.Errorf("%s mode %v; want an executable regular file", p.Product.Start, st.Mode())
	}
}

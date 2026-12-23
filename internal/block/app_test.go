package block

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nao1215/block/internal/diag"
	"github.com/nao1215/block/internal/fakegh"
	"github.com/nao1215/block/internal/fetch"
	"github.com/nao1215/block/internal/github"
	"github.com/nao1215/block/internal/lockfile"
	"github.com/nao1215/block/internal/manifest"
	"github.com/nao1215/block/internal/platform"
	"github.com/nao1215/block/internal/recipe"
	"github.com/nao1215/block/internal/store"
	"github.com/nao1215/block/internal/version"
	"github.com/nao1215/block/registry"
)

// harness is an App wired to an in-process fake GitHub, a private store and
// a temp project directory.
type harness struct {
	*App
	fake   *fakegh.Server
	srv    *httptest.Server
	stdout *bytes.Buffer
	stderr *bytes.Buffer
}

func newHarness(t *testing.T, snapshot string) *harness {
	t.Helper()
	fake := fakegh.New(fakegh.Fixtures())
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	fake.SetBase(srv.URL)
	reg, err := registry.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	st := &store.Store{Root: filepath.Join(t.TempDir(), "home")}
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	h := &harness{fake: fake, srv: srv, stdout: out, stderr: errOut}
	h.App = &App{
		Dir:      t.TempDir(),
		Platform: platform.Platform{OS: "linux", Arch: "amd64"},
		Registry: reg,
		Releases: &github.Client{BaseURL: srv.URL + snapshot, HTTP: srv.Client()},
		Fetcher:  fetch.New(st.CacheDir(), "block/test"),
		Store:    st,
		Stdout:   out,
		Stderr:   errOut,
	}
	return h
}

// later moves the fake GitHub from t1 to the latest point in time.
func (h *harness) later() {
	h.Releases = &github.Client{BaseURL: h.srv.URL, HTTP: h.srv.Client()}
}

// offline makes any upstream call fail loudly.
func (h *harness) offline() {
	h.Releases = &github.Client{BaseURL: "http://127.0.0.1:1", HTTP: h.srv.Client()}
}

func (h *harness) manifest(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(h.ManifestPath(), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) lockText(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(h.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (h *harness) reset() {
	h.stdout.Reset()
	h.stderr.Reset()
}

func TestLockResolvesAndRelocks(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if h.stdout.String() != "foundry  locked 1.7.4\nwrote block.lock\n" {
		t.Errorf("stdout = %q", h.stdout)
	}
	// GitHub publishes a digest for foundry's assets: nothing is downloaded.
	if h.stderr.Len() != 0 {
		t.Errorf("stderr = %q", h.stderr)
	}
	first := h.lockText(t)
	for _, forbidden := range []string{"repo =", "asset =", "source ="} {
		if strings.Contains(first, forbidden) {
			t.Errorf("lockfile contains recipe field %q", forbidden)
		}
	}

	// Nothing new upstream: lock is a no-op that touches nothing.
	h.reset()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if h.stdout.String() != "foundry  1.7.4\nblock.lock is up to date\n" || h.stderr.Len() != 0 {
		t.Errorf("stdout = %q, stderr = %q", h.stdout, h.stderr)
	}
	if h.lockText(t) != first {
		t.Error("lockfile changed on a no-op lock")
	}

	// A new platform fetches only that artifact from the pinned release.
	h.manifest(t, "platforms = [\"linux/amd64\", \"darwin/arm64\"]\n[tools]\nfoundry = \"1.7\"\n")
	h.reset()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if h.stderr.Len() != 0 {
		t.Errorf("stderr = %q", h.stderr)
	}
	l, err := lockfile.Load(h.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	if tool, _ := l.Tool("foundry"); len(tool.Artifacts) != 2 || !strings.Contains(tool.Artifacts[0].URL, "darwin_arm64") {
		t.Errorf("artifacts = %+v", tool.Artifacts)
	}

	// Upstream publishes 1.7.5: lock moves the pin.
	h.later()
	h.reset()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.stdout.String(), "foundry  1.7.4 -> 1.7.5\nwrote block.lock") {
		t.Errorf("stdout = %q", h.stdout)
	}

	// A tightened constraint moves the pin back.
	h.manifest(t, "[tools]\nfoundry = \"1.6\"\n")
	h.reset()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.stdout.String(), "foundry  1.7.5 -> 1.6.0") {
		t.Errorf("stdout = %q", h.stdout)
	}
}

func TestLockWithoutUpstreamDigestDownloadsOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools.foo]\nversion = \"1.2\"\n[tools.foo.source]\ntype = \"github_release\"\nrepo = \"example/foo\"\nasset = \"foo_{version}_{os}_{arch}.tar.gz\"\nbin = [\"foo\"]\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if strings.Count(h.stderr.String(), "downloading ") != 1 {
		t.Errorf("stderr = %q", h.stderr)
	}
	if !strings.Contains(h.lockText(t), `source = "sha256:`) {
		t.Error("a project-local tool must record its source fingerprint")
	}
	h.reset()
	if err := h.Lock(ctx, nil, false); err != nil || h.stderr.Len() != 0 {
		t.Errorf("relock = %v, stderr %q (artifact must be reused)", err, h.stderr)
	}
}

func TestLockHTTPSourceAndRawExecutable(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools.geth]\nversion = \"1.17\"\n[tools.geth.source]\ntype = \"http\"\nrepo = \"ethereum/go-ethereum\"\nurl = \""+h.srv.URL+"/blobs/geth-{os}-{arch}-{version}-{commit}.tar.gz\"\nstrip_components = 1\nbin = [\"geth\"]\n\n[tools.rawbin]\nversion = \"1\"\n[tools.rawbin.source]\ntype = \"github_release\"\nrepo = \"example/rawbin\"\nasset = \"rawbin-{os}-{arch}\"\nbin = [\"rawbin\"]\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	lock := h.lockText(t)
	if !strings.Contains(lock, "/blobs/geth-linux-amd64-1.17.4-") || !strings.Contains(lock, "strip_components = 1") || !strings.Contains(lock, "/rawbin-linux-amd64\"") {
		t.Errorf("lock = %s", lock)
	}
	h.offline()
	h.reset()
	if err := h.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	h.reset()
	if code, err := h.Exec([]string{"geth", "version"}, nil); err != nil || code != 0 || !strings.Contains(h.stdout.String(), "geth 1.17.4 (fake)") {
		t.Errorf("Exec(geth) = %d, %v, %q", code, err, h.stdout)
	}
	h.reset()
	if code, err := h.Exec([]string{"rawbin"}, nil); err != nil || code != 0 || !strings.Contains(h.stdout.String(), "rawbin 1.0.0 (fake)") {
		t.Errorf("Exec(rawbin) = %d, %v, %q", code, err, h.stdout)
	}
	// T2: geth 1.17.5 is tagged; the commit-named blob resolves too.
	h.later()
	h.reset()
	err := h.Lock(ctx, nil, true)
	if !errors.Is(err, ErrOutdated) || !strings.Contains(h.stdout.String(), "geth    1.17.4 -> 1.17.5") {
		t.Errorf("check = %v, %q", err, h.stdout)
	}
}

// TestLockHTTPSourcePassesOverATagWithNoFilesYet: Bitcoin Core pushes a tag
// days before bitcoincore.org serves its binaries (v32.2 was tagged on
// 2026-12-20 and answered 404 for every platform). lock has to pin the newest
// version that can be downloaded, and --check has to agree with it.
func TestLockHTTPSourcePassesOverATagWithNoFilesYet(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	source := func(constraint string) string {
		return `platforms = ["linux/amd64", "darwin/arm64"]

[tools.lagging]
version = "` + constraint + `"

[tools.lagging.source]
type = "http"
repo = "example/lagging"
url = "` + h.srv.URL + `/blobs/lagging-{version}/lagging-{version}-{target}.tar.gz"
strip_components = 1
bin = ["bin/laggingd"]

[tools.lagging.source.target]
"linux/amd64" = "x86_64-linux-gnu"
"darwin/arm64" = "arm64-apple-darwin"
`
	}
	h.manifest(t, source("29"))
	if err := h.Lock(context.Background(), nil, false); err != nil {
		t.Fatalf("Lock() = %v, want the newest version that has files", err)
	}
	if got := h.stdout.String(); !strings.Contains(got, "locked 29.4") {
		t.Errorf("stdout = %q, want 29.4 locked", got)
	}
	if err := h.Lock(context.Background(), nil, true); err != nil {
		t.Errorf("Lock(check) = %v, want the lockfile to be current", err)
	}
	// A version asked for by its full name is never swapped for another: the
	// refusal names the file that is not there.
	h.manifest(t, source("29.5"))
	err := h.Lock(context.Background(), nil, false)
	if diag.Of(err) != diag.DownloadFailed || !strings.Contains(err.Error(), "lagging-29.5-arm64-apple-darwin.tar.gz: 404 Not Found") {
		t.Errorf("Lock(29.5) = %v, want the 404 of its archive", err)
	}
}

func TestLockNamesOnlyThoseTools(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\nhermes = \"1.13\"\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	h.later()
	h.reset()
	if err := h.Lock(ctx, []string{"hermes"}, false); err != nil {
		t.Fatal(err)
	}
	if h.stdout.String() != "foundry  1.7.4\nhermes   1.13.0 -> 1.13.1\nwrote block.lock\n" {
		t.Errorf("stdout = %q", h.stdout)
	}
	if err := h.Lock(ctx, []string{"geth"}, false); err == nil || err.Error() != `tool "geth" is not declared in block.toml` {
		t.Errorf("Lock(unknown) error = %v", err)
	}
	// A kept pin still gets an artifact for a newly declared platform: the
	// pinned version is resolved exactly, not moved.
	h.manifest(t, "platforms = [\"linux/amd64\", \"darwin/arm64\"]\n[tools]\nfoundry = \"1.7\"\nhermes = \"1.13\"\n")
	h.reset()
	if err := h.Lock(ctx, []string{"hermes"}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.stdout.String(), "foundry  1.7.4 (artifact for darwin/arm64 added)") {
		t.Errorf("stdout = %q (foundry must keep its pin and gain the platform)", h.stdout)
	}
	l, err := lockfile.Load(h.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	foundry, _ := l.Tool("foundry")
	if len(foundry.Artifacts) != 2 || foundry.Version != "1.7.4" {
		t.Errorf("foundry = %+v", foundry)
	}
	if a, ok := foundry.Artifact(platform.Platform{OS: "darwin", Arch: "arm64"}); !ok || !strings.Contains(a.URL, "v1.7.4/foundry_v1.7.4_darwin_arm64") {
		t.Errorf("darwin artifact = %+v, %v", a, ok)
	}
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\nhermes = \"1.13\"\n")

	// A named lock still resolves a tool that was never pinned or whose
	// constraint changed, because the old pin is not reusable.
	h.manifest(t, "[tools]\nfoundry = \"1.6\"\nhermes = \"1.13\"\n")
	h.reset()
	if err := h.Lock(ctx, []string{"hermes"}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.stdout.String(), "foundry  1.7.4 -> 1.6.0") {
		t.Errorf("stdout = %q", h.stdout)
	}
}

func TestLockCheck(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\nhermes = \"1.13\"\n")
	ctx := context.Background()
	// No lock yet: everything is missing.
	err := h.Lock(ctx, nil, true)
	if !errors.Is(err, ErrOutdated) || h.stdout.String() != "foundry  missing 1.7.4\nhermes   missing 1.13.0\n" {
		t.Errorf("check(no lock) = %v, %q", err, h.stdout)
	}
	if _, err := os.Stat(h.LockPath()); err == nil {
		t.Fatal("check wrote block.lock")
	}
	if h.stderr.Len() != 0 {
		t.Errorf("check downloaded something: %q", h.stderr)
	}
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	before := h.lockText(t)
	h.reset()
	if err := h.Lock(ctx, nil, true); err != nil || h.stdout.String() != "foundry  1.7.4 (up-to-date)\nhermes   1.13.0 (up-to-date)\n" {
		t.Errorf("check(current) = %v, %q", err, h.stdout)
	}
	h.later()
	h.reset()
	err = h.Lock(ctx, nil, true)
	if !errors.Is(err, ErrOutdated) || h.stdout.String() != "foundry  1.7.4 -> 1.7.5\nhermes   1.13.0 -> 1.13.1\n" {
		t.Errorf("check(outdated) = %v, %q", err, h.stdout)
	}
	if h.lockText(t) != before || h.stderr.Len() != 0 {
		t.Error("check modified block.lock or downloaded")
	}
	// check never downloads, even for tools without an upstream digest.
	h.manifest(t, "[tools.foo]\nversion = \"1.2\"\n[tools.foo.source]\ntype = \"github_release\"\nrepo = \"example/foo\"\nasset = \"foo_{version}_{os}_{arch}.tar.gz\"\nbin = [\"foo\"]\n")
	h.reset()
	if err := h.Lock(ctx, nil, true); !errors.Is(err, ErrOutdated) || h.stderr.Len() != 0 {
		t.Errorf("check(no digest) = %v, stderr %q", err, h.stderr)
	}
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\nhermes = \"1.13\"\n")
	// A dropped tool and a new platform are changes too.
	h.manifest(t, "platforms = [\"linux/amd64\", \"darwin/arm64\"]\n[tools]\nfoundry = \"1.7.4\"\n")
	h.reset()
	err = h.Lock(ctx, nil, true)
	if !errors.Is(err, ErrOutdated) || !strings.Contains(h.stdout.String(), "hermes   1.13.0 (no longer in block.toml)") {
		t.Errorf("check(dropped) = %v, %q", err, h.stdout)
	}
	if h.lockText(t) != before {
		t.Error("check modified block.lock")
	}
}

// setRegistry replaces the built-in registry with one recipe, so that a test
// can change what the registry says about a tool the way a registry update
// would.
func (h *harness) setRegistry(t *testing.T, body string) {
	t.Helper()
	reg, err := registry.Load(fstest.MapFS{"foundry.toml": {Data: []byte(body)}})
	if err != nil {
		t.Fatal(err)
	}
	h.Registry = reg
}

const foundryRecipe = `name = "foundry"
ecosystems = ["ethereum"]
description = "Fast Ethereum application toolkit"
[source]
type = "github_release"
repo = "foundry-rs/foundry"
asset = "foundry_v{version}_{os}_{arch}.tar.gz"
bin = ["forge", "cast", "anvil", "chisel"]
`

// TestLockCheckDetectsMetadataChanges covers what a version comparison alone
// misses: block lock would rewrite block.lock for any of these, so
// lock --check has to say so.
func TestLockCheckDetectsMetadataChanges(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// change is applied after the initial lock; none of them moves the
		// resolved version.
		change func(t *testing.T, h *harness)
		want   string
	}{
		{
			name: "constraint narrowed to the version it already resolved",
			change: func(t *testing.T, h *harness) {
				h.manifest(t, "[tools]\nfoundry = \"1.7.4\"\n")
			},
			want: "foundry  1.7.4 (constraint)",
		},
		{
			name: "registry recipe renamed the executables",
			change: func(t *testing.T, h *harness) {
				h.setRegistry(t, strings.Replace(foundryRecipe, `bin = ["forge", "cast", "anvil", "chisel"]`, `bin = ["forge"]`, 1))
			},
			want: "foundry  1.7.4 (bin)",
		},
		{
			name: "registry recipe changed how the archive is unpacked",
			change: func(t *testing.T, h *harness) {
				h.setRegistry(t, foundryRecipe+"strip_components = 1\n")
			},
			want: "foundry  1.7.4 (strip_components)",
		},
		{
			name: "registry recipe selects a different asset",
			change: func(t *testing.T, h *harness) {
				// The upstream renamed what it calls this architecture.
				h.setRegistry(t, foundryRecipe+"[source.arch]\namd64 = \"arm64\"\n")
			},
			want: "foundry  1.7.4 (artifact for linux/amd64)",
		},
		{
			name: "the tool moved to a project-local source",
			change: func(t *testing.T, h *harness) {
				h.manifest(t, "[tools.foundry]\nversion = \"1.7\"\n[tools.foundry.source]\ntype = \"github_release\"\nrepo = \"foundry-rs/foundry\"\nasset = \"foundry_v{version}_{os}_{arch}.tar.gz\"\nbin = [\"forge\"]\n")
			},
			want: "foundry  1.7.4 (bin, source)",
		},
		{
			name: "a platform was added",
			change: func(t *testing.T, h *harness) {
				h.manifest(t, "platforms = [\"linux/amd64\", \"darwin/arm64\"]\n[tools]\nfoundry = \"1.7\"\n")
			},
			want: "foundry  1.7.4 (artifact for darwin/arm64 added)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, "/t1")
			h.manifest(t, "[tools]\nfoundry = \"1.7\"\n")
			ctx := context.Background()
			if err := h.Lock(ctx, nil, false); err != nil {
				t.Fatal(err)
			}
			before := h.lockText(t)
			h.reset()
			// Nothing has changed yet: check must be quiet.
			if err := h.Lock(ctx, nil, true); err != nil {
				t.Fatalf("check before the change = %v, %q", err, h.stdout)
			}

			tt.change(t, h)
			h.reset()
			err := h.Lock(ctx, nil, true)
			if !errors.Is(err, ErrOutdated) {
				t.Fatalf("check = %v, want ErrOutdated; stdout %q", err, h.stdout)
			}
			if got := strings.TrimRight(h.stdout.String(), "\n"); got != tt.want {
				t.Errorf("check stdout = %q, want %q", got, tt.want)
			}
			if h.lockText(t) != before {
				t.Error("check rewrote block.lock")
			}
			if h.stderr.Len() != 0 {
				t.Errorf("check downloaded something: %q", h.stderr)
			}

			// And the change really does land when lock runs for real.
			h.reset()
			if err := h.Lock(ctx, nil, false); err != nil {
				t.Fatal(err)
			}
			if h.lockText(t) == before {
				t.Error("lock did not apply the change check reported")
			}
			h.reset()
			if err := h.Lock(ctx, nil, true); err != nil {
				t.Errorf("check after lock = %v, %q", err, h.stdout)
			}
		})
	}
}

// TestLockAppliesRegistryRecipeChangesAtTheSameVersion is the other half of
// that contract: a recipe fix has to reach the lockfile even when the
// upstream version is unchanged, and sync must keep working from the old
// lockfile until it does.
func TestLockAppliesRegistryRecipeChangesAtTheSameVersion(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := h.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	before := h.lockText(t)

	// The registry now names a different asset for this architecture, and
	// says the release ships only forge.
	h.setRegistry(t, strings.Replace(foundryRecipe,
		`bin = ["forge", "cast", "anvil", "chisel"]`, `bin = ["forge"]`, 1)+"[source.arch]\namd64 = \"arm64\"\n")

	// sync is unaffected: it installs the artifacts the lockfile records.
	h.reset()
	if err := h.Sync(ctx); err != nil {
		t.Fatalf("a registry change must not stale an existing lock: %v", err)
	}
	if h.stdout.String() != "foundry  1.7.4  cached\ncommands: anvil, cast, chisel, forge\n" || h.lockText(t) != before {
		t.Errorf("sync = %q, lock changed = %v", h.stdout, h.lockText(t) != before)
	}

	// lock picks the new recipe up, at the same version.
	h.reset()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.stdout.String(), "foundry  1.7.4 (bin, artifact for linux/amd64)") {
		t.Errorf("lock stdout = %q", h.stdout)
	}
	l, err := lockfile.Load(h.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	tool, _ := l.Tool("foundry")
	art, _ := tool.Artifact(h.Platform)
	if !strings.HasSuffix(art.URL, "foundry_v1.7.4_linux_arm64.tar.gz") || strings.Join(tool.Bin, ",") != "forge" {
		t.Errorf("lock = %+v", tool)
	}
	h.reset()
	if err := h.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if h.stdout.String() != "foundry  1.7.4  installed\ncommands: forge\n" {
		t.Errorf("sync = %q", h.stdout)
	}
}

// TestLockReusesDigestForAnUnchangedURL keeps the download budget honest: a
// re-lock that resolves the same artifact must not fetch it again.
func TestLockReusesDigestForAnUnchangedURL(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	// example/foo publishes no digest, so the first lock has to download.
	h.manifest(t, "[tools.foo]\nversion = \"1.2\"\n[tools.foo.source]\ntype = \"github_release\"\nrepo = \"example/foo\"\nasset = \"foo_{version}_{os}_{arch}.tar.gz\"\nbin = [\"foo\"]\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if strings.Count(h.stderr.String(), "downloading ") != 1 {
		t.Fatalf("first lock stderr = %q", h.stderr)
	}
	h.reset()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if h.stderr.Len() != 0 {
		t.Errorf("re-locking downloaded again: %q", h.stderr)
	}
}

func TestLockErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, manifest, want string
	}{
		{"unknown tool", "[tools]\nnot-a-tool = \"1\"\n", `unknown tool "not-a-tool": it is not in the registry (run "block list" to see the supported tools); define [tools.not-a-tool.source] in block.toml`},
		{"no match", "[tools]\nfoundry = \"9\"\n", `foundry: no version of foundry-rs/foundry matches "9"`},
		{"prerelease only", "[tools]\nfoundry = \"1.9\"\n", `foundry: no published release of foundry-rs/foundry matches "1.9"`},
		{"unsupported platform", "[tools.maconly]\nversion = \"0.1\"\n[tools.maconly.source]\ntype = \"github_release\"\nrepo = \"example/maconly\"\nasset = \"maconly_{version}_{os}_{arch}.tar.gz\"\nplatforms = [\"darwin/arm64\"]\nbin = [\"maconly\"]\n", "maconly: unsupported platform linux/amd64 (available: darwin/arm64)"},
		{"missing repo", "[tools.ghost]\nversion = \"1\"\n[tools.ghost.source]\ntype = \"github_release\"\nrepo = \"example/ghost\"\nasset = \"ghost_{version}.tar.gz\"\nbin = [\"ghost\"]\n", "ghost: repository example/ghost: not found"},
		{"bad manifest", "[tools]\n", "block.toml: no tools declared"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, "")
			h.manifest(t, tt.manifest)
			err := h.Lock(context.Background(), nil, false)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Lock() error = %v, want containing %q", err, tt.want)
			}
			if _, err := os.Stat(h.LockPath()); err == nil {
				t.Error("a failed lock wrote block.lock")
			}
		})
	}
	h := newHarness(t, "")
	if err := h.Lock(context.Background(), nil, false); err == nil || err.Error() != "block.toml not found" {
		t.Errorf("Lock(no manifest) error = %v", err)
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()
	m, err := manifest.Parse([]byte("[tools]\nfoundry = \"1.7\"\nhermes = \"1.13\"\n[tools.foo]\nversion = \"1\"\n[tools.foo.source]\ntype = \"github_release\"\nrepo = \"example/foo\"\nasset = \"foo_{version}.tar.gz\"\nbin = [\"foo\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := lockfile.Parse([]byte(`version = 1
[[tools]]
name = "foundry"
constraint = "1.6"
version = "1.6.0"
bin = ["forge"]
source = "sha256:same"
[[tools.artifacts]]
platform = "darwin/arm64"
url = "https://example.com/a.tar.gz"
sha256 = "593c607acd4d8fe57f560298f64779441a0aa7461893223def00eeedc612d0bb"

[[tools]]
name = "foo"
constraint = "1"
version = "1.0.0"
bin = ["foo"]
source = "sha256:old"

[[tools]]
name = "legacy"
constraint = "1"
version = "1.0.0"
bin = ["legacy"]
source = "sha256:x"
`))
	if err != nil {
		t.Fatal(err)
	}
	got := Check(m, l, []platform.Platform{{OS: "linux", Arch: "amd64"}})
	want := []string{
		"foo: the source definition changed since block.lock was resolved",
		"foo: block.lock has no artifact for linux/amd64",
		`foundry: block.toml wants "1.7" but block.lock was resolved from "1.6"`,
		// foundry is a registry tool in this manifest and the pin beside it
		// carries a fingerprint, so the [tools.foundry.source] it was
		// resolved from is gone: a change like any other.
		"foundry: the source definition changed since block.lock was resolved",
		"foundry: block.lock has no artifact for linux/amd64",
		"hermes is declared in block.toml but missing from block.lock",
		"legacy is in block.lock but not declared in block.toml",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Check() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if reasons := Check(m, l, nil); len(reasons) != 5 {
		t.Errorf("Check(no platforms) = %v", reasons)
	}
	// A registry recipe change never stales a lock: only local sources carry
	// a fingerprint.
	m2, _ := manifest.Parse([]byte("[tools]\nfoundry = \"1.6\"\n"))
	l2, _ := lockfile.Parse([]byte("version = 1\n[[tools]]\nname = \"foundry\"\nconstraint = \"1.6\"\nversion = \"1.6.0\"\nbin = [\"forge\"]\n"))
	if reasons := Check(m2, l2, nil); len(reasons) != 0 {
		t.Errorf("Check(registry tool without source) = %v", reasons)
	}
}

func TestSyncAndExecContract(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\n")
	ctx := context.Background()

	if err := h.Sync(ctx); err == nil || err.Error() != `block.lock not found; run "block lock"` {
		t.Errorf("Sync(no lock) error = %v", err)
	}
	if _, err := h.Exec([]string{"forge"}, nil); err == nil || !strings.Contains(err.Error(), `block.lock not found`) {
		t.Errorf("Exec(no lock) error = %v", err)
	}
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Exec([]string{"forge"}, nil); err == nil || err.Error() != `foundry 1.7.4 is not installed; run "block sync"` {
		t.Errorf("Exec(before sync) error = %v", err)
	}
	before := h.lockText(t)

	// Upstream moves on and the API goes away: sync must neither notice nor care.
	h.offline()
	h.reset()
	if err := h.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if h.stdout.String() != "foundry  1.7.4  installed\ncommands: anvil, cast, chisel, forge\n" {
		t.Errorf("Sync() stdout = %q", h.stdout)
	}
	if h.lockText(t) != before {
		t.Error("sync rewrote block.lock")
	}
	h.reset()
	if err := h.Sync(ctx); err != nil || h.stdout.String() != "foundry  1.7.4  cached\ncommands: anvil, cast, chisel, forge\n" {
		t.Errorf("Sync(again) = %q, %v", h.stdout, err)
	}
	dirs, err := h.Env()
	if err != nil || len(dirs) != 1 || !strings.HasPrefix(dirs[0], filepath.Join(h.Store.Root, "tools", "foundry", "1.7.4-")) {
		t.Errorf("Env() = %v, %v", dirs, err)
	}
	h.reset()
	code, err := h.Exec([]string{"forge", "test"}, nil)
	if err != nil || code != 0 || h.stdout.String() != "forge 1.7.4 (fake)\nargs: test\n" {
		t.Errorf("Exec() = %d, %v, stdout %q", code, err, h.stdout)
	}
	code, err = h.Exec([]string{"cast", "--exit", "7"}, nil)
	if err != nil || code != 7 {
		t.Errorf("Exec(exit 7) = %d, %v", code, err)
	}
	if _, err := h.Exec(nil, nil); err == nil {
		t.Error("Exec(no args) succeeded")
	}
	if _, err := h.Exec([]string{"no-such-command-xyz"}, nil); err == nil || !strings.Contains(err.Error(), `command "no-such-command-xyz" not found`) {
		t.Errorf("Exec(missing) error = %v", err)
	}

	// A stale manifest stops sync; nothing is resolved or written.
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\nhermes = \"1.13\"\n")
	err = h.Sync(ctx)
	if err == nil || err.Error() != "block.lock is stale; run \"block lock\"\n  hermes is declared in block.toml but missing from block.lock" {
		t.Errorf("Sync(stale) error = %v", err)
	}
	if h.lockText(t) != before {
		t.Error("sync modified block.lock")
	}
	// A changed project-local source is stale too.
	h.manifest(t, "[tools.foundry]\nversion = \"1.7\"\n[tools.foundry.source]\ntype = \"github_release\"\nrepo = \"foundry-rs/foundry\"\nasset = \"foundry_v{version}_{os}_{arch}.tar.gz\"\nbin = [\"forge\"]\n")
	err = h.Sync(ctx)
	if err == nil || !strings.Contains(err.Error(), "foundry: the source definition changed since block.lock was resolved") {
		t.Errorf("Sync(source changed) error = %v", err)
	}
}

// TestExecRefusesAStaleLock: running the previous toolchain after block.toml
// changed is exactly the reproducibility hole block exists to close.
func TestExecRefusesAStaleLock(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := h.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	before := h.lockText(t)

	// The subtests share one project on purpose: each edits the manifest of
	// the toolchain the previous one left installed.
	for _, tt := range []struct { //nolint:paralleltest // shared project state
		name, manifest, want string
	}{
		{"a tool was added", "[tools]\nfoundry = \"1.7\"\nhermes = \"1.13\"\n", "hermes is declared in block.toml but missing from block.lock"},
		{"a constraint changed", "[tools]\nfoundry = \"1.6\"\n", `foundry: block.toml wants "1.6" but block.lock was resolved from "1.7"`},
		{"a tool was removed", "[tools]\nhermes = \"1.13\"\n", "foundry is in block.lock but not declared in block.toml"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h.manifest(t, tt.manifest)
			h.reset()
			_, err := h.Exec([]string{"forge"}, nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Exec() error = %v, want containing %q", err, tt.want)
			}
			if !strings.Contains(err.Error(), `block.lock is stale; run "block lock"`) {
				t.Errorf("the error should say how to fix it: %v", err)
			}
			if h.stdout.Len() != 0 {
				t.Errorf("the tool ran anyway: %q", h.stdout)
			}
			// Refusing must stay a read-only, offline verdict.
			if h.lockText(t) != before || h.stderr.Len() != 0 {
				t.Error("exec wrote the lockfile or reached the network")
			}
		})
	}
}

// TestCommandConflict: two tools providing the same command would leave the
// choice to PATH order, which is not something a project can depend on.
func TestCommandConflict(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	// example/rawbin ships a "rawbin" executable; declare a second tool that
	// claims the same command name.
	const twoTools = `[tools.rawbin]
version = "1"
[tools.rawbin.source]
type = "github_release"
repo = "example/rawbin"
asset = "rawbin-{os}-{arch}"
bin = ["rawbin"]

[tools.clash]
version = "1"
[tools.clash.source]
type = "github_release"
repo = "example/rawbin"
asset = "rawbin-{os}-{arch}"
bin = ["rawbin"]
`
	h := newHarness(t, "/t1")
	h.manifest(t, twoTools)
	ctx := context.Background()
	const want = `tools "clash" and "rawbin" both provide the command "rawbin"; remove one from block.toml`
	err := h.Lock(ctx, nil, false)
	if err == nil || err.Error() != want {
		t.Fatalf("Lock() error = %v, want %q", err, want)
	}
	if _, statErr := os.Stat(h.LockPath()); statErr == nil {
		t.Error("a conflicting toolchain was written to block.lock")
	}

	// A lockfile that already contains the conflict — hand-written, or
	// merged from a branch — is refused by sync and exec too.
	h.manifest(t, "[tools.rawbin]\nversion = \"1\"\n[tools.rawbin.source]\ntype = \"github_release\"\nrepo = \"example/rawbin\"\nasset = \"rawbin-{os}-{arch}\"\nbin = [\"rawbin\"]\n")
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	l, err := lockfile.Load(h.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	clash := l.Tools[0]
	clash.Name = "clash"
	l.Tools = append(l.Tools, clash)
	if err := lockfile.Write(h.LockPath(), l); err != nil {
		t.Fatal(err)
	}
	h.manifest(t, twoTools)
	if err := h.Sync(ctx); err == nil || err.Error() != want {
		t.Errorf("Sync() error = %v, want %q", err, want)
	}
	if _, err := h.Exec([]string{"rawbin"}, nil); err == nil || err.Error() != want {
		t.Errorf("Exec() error = %v, want %q", err, want)
	}
}

// The other half of the same rule: a command name that means two executables
// inside one tool. block used to allow it, and then disagreed with itself —
// the toolchain's command map took the last entry, PATH took the first.
func TestCommandConflictWithinOneTool(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	tests := []struct {
		name string
		bin  string
		want string
	}{
		{
			name: "the same command in two directories",
			bin:  `bin = ["a/foo", "b/foo"]`,
			want: `bin "a/foo" and "b/foo" are both the command "foo"`,
		},
		{
			// Windows resolves a command on PATH without regard to case, so
			// this toolchain would install on Linux and collide there. block
			// refuses it on every platform rather than shipping a lockfile
			// that only works on some of them.
			name: "the same command in two spellings",
			bin:  `bin = ["foo", "Foo"]`,
			want: `bin "foo" and "Foo" are both the command "Foo"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, "/t1")
			// An archive, so the raw-executable rule ("exactly one bare bin
			// name") is not what refuses this; the ambiguity is.
			h.manifest(t, `[tools.foo]
version = "1"
[tools.foo.source]
type = "github_release"
repo = "example/foo"
asset = "foo_{version}_{os}_{arch}.tar.gz"
`+tt.bin+"\n")
			err := h.Lock(context.Background(), nil, false)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Lock() error = %v, want it to contain %q", err, tt.want)
			}
			if _, statErr := os.Stat(h.LockPath()); statErr == nil {
				t.Error("an ambiguous toolchain was written to block.lock")
			}
		})
	}
}

// And a lockfile that already carries the ambiguity — hand-edited, or merged
// from a branch — is refused by lock, sync and exec alike.
func TestAmbiguousLockfileIsRefusedEverywhere(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	l, err := lockfile.Load(h.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	// foundry ships forge; add a second path that is the same command.
	l.Tools[0].Bin = append(l.Tools[0].Bin, "extra/FORGE")
	if err := lockfile.Write(h.LockPath(), l); err != nil {
		t.Fatal(err)
	}
	const want = `are both the command "FORGE"`
	if err := h.Sync(ctx); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Sync() error = %v, want it to contain %q", err, want)
	}
	if _, err := h.Exec([]string{"forge"}, nil); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Exec() error = %v, want it to contain %q", err, want)
	}
	if err := h.Lock(ctx, nil, false); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Lock() error = %v, want it to contain %q", err, want)
	}
}

// TestSyncAndExecRejectDamagedInstalls: a restored CI cache can be truncated
// or partial, and a directory that merely exists proves nothing.
func TestSyncAndExecRejectDamagedInstalls(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := h.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	dirs, err := h.Env()
	if err != nil {
		t.Fatal(err)
	}
	installed := dirs[0]

	// Damage it the way a half-restored cache would.
	if err := os.Remove(filepath.Join(installed, "cast")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Env(); err == nil || !strings.Contains(err.Error(), `run "block sync"`) {
		t.Errorf("Env() error = %v, want it to point at sync", err)
	}
	if _, err := h.Exec([]string{"forge"}, nil); err == nil {
		t.Error("exec ran from a damaged install")
	}
	// sync repairs it rather than calling it cached.
	h.reset()
	if err := h.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if h.stdout.String() != "foundry  1.7.4  installed\ncommands: anvil, cast, chisel, forge\n" {
		t.Errorf("sync = %q, want a reinstall", h.stdout)
	}
	if _, err := h.Env(); err != nil {
		t.Errorf("Env() after repair = %v", err)
	}

	// A corrupt cached blob is re-downloaded rather than trusted.
	blobs, err := os.ReadDir(filepath.Join(h.Store.CacheDir(), "sha256"))
	if err != nil || len(blobs) == 0 {
		t.Fatalf("cache = %v, %v", blobs, err)
	}
	blob := filepath.Join(h.Store.CacheDir(), "sha256", blobs[0].Name())
	if err := os.WriteFile(blob, []byte("truncated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(installed); err != nil {
		t.Fatal(err)
	}
	h.reset()
	if err := h.Sync(ctx); err != nil {
		t.Fatalf("sync with a corrupt cache = %v", err)
	}
	if _, err := h.Env(); err != nil {
		t.Errorf("Env() = %v", err)
	}
}

func TestSyncPlatformHandling(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	h.manifest(t, "platforms = [\"darwin/arm64\"]\n[tools]\nfoundry = \"1.7\"\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	before := h.lockText(t)
	// The manifest names the platforms it supports and this machine is not
	// one of them, so the lockfile has no artifact for it and re-running
	// lock would write the same file back. What has to change is block.toml,
	// and that is what both commands say.
	want := `block.toml declares platforms darwin/arm64, and this machine is linux/amd64; add "linux/amd64" to that list and run "block lock"`
	err := h.Sync(ctx)
	if err == nil || err.Error() != want {
		t.Errorf("Sync() error = %v, want %s", err, want)
	}
	if _, err := h.Env(); err == nil || err.Error() != want {
		t.Errorf("Env() error = %v, want %s", err, want)
	}
	if h.lockText(t) != before {
		t.Error("sync added a platform on its own")
	}
	h.Platform = platform.Platform{OS: "plan9", Arch: "amd64"}
	if err := h.Sync(ctx); err == nil || err.Error() != "unsupported platform plan9/amd64" {
		t.Errorf("Sync(plan9) error = %v", err)
	}
}

func TestSyncChecksumMismatch(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	l, err := lockfile.Load(h.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	tool, _ := l.Tool("foundry")
	tool.Artifacts[0].SHA256 = strings.Repeat("0", 64)
	if err := lockfile.Write(h.LockPath(), l); err != nil {
		t.Fatal(err)
	}
	err = h.Sync(ctx)
	if err == nil || !strings.Contains(err.Error(), "foundry: checksum mismatch for ") {
		t.Errorf("Sync() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.Store.Root, "tools")); err == nil {
		t.Error("a mismatching artifact was installed")
	}
}

func TestSyncRefusesBadArchives(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, repo, bin, want string
	}{
		{"traversal", "example/evil", "evil", `refusing to extract "../escape": path escapes the destination`},
		{"symlink out of the install", "example/linky", "linky", `refusing to extract "etc-passwd": it links to the absolute path "/etc/passwd"`},
		{"missing bin", "example/nobin", "nobin", `executable "nobin" is missing`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, "")
			name := strings.TrimPrefix(tt.repo, "example/")
			h.manifest(t, "[tools."+name+"]\nversion = \"1\"\n[tools."+name+".source]\ntype = \"github_release\"\nrepo = \""+tt.repo+"\"\nasset = \""+name+"_{version}_{os}_{arch}.tar.gz\"\nbin = [\""+tt.bin+"\"]\n")
			ctx := context.Background()
			if err := h.Lock(ctx, nil, false); err != nil {
				t.Fatal(err)
			}
			err := h.Sync(ctx)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Sync() error = %v, want containing %q", err, tt.want)
			}
			entries, _ := os.ReadDir(filepath.Join(h.Store.Root, "tools", name))
			if len(entries) != 0 {
				t.Errorf("install dir not clean: %v", entries)
			}
		})
	}
}

func TestAssetName(t *testing.T) {
	t.Parallel()
	if got := assetName("https://github.com/o/r/releases/download/v1/foo_v1_linux_amd64.tar.gz?x=1"); got != "foo_v1_linux_amd64.tar.gz" {
		t.Errorf("assetName() = %q", got)
	}
	if got := assetName("://bad"); got != "://bad" {
		t.Errorf("assetName(bad) = %q", got)
	}
}

// A tool removed from block.toml loses its pin when block.lock is written.
// check mode said so all along; the run that actually drops it has to say so
// too, or the only report of the change is the diff of a generated file.
func TestLockAnnouncesADroppedTool(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\nhermes = \"1.13\"\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	h.reset()
	h.manifest(t, "[tools]\nfoundry = \"1.7\"\n")
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	want := "foundry  1.7.4\nhermes   1.13.0 (no longer in block.toml)\nwrote block.lock\n"
	if h.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", h.stdout, want)
	}
	if strings.Contains(h.lockText(t), "hermes") {
		t.Error("the pin was announced but not dropped")
	}
}

// Every command block runs inherits the toolchain's PATH. An inherited PATH
// that is empty must not become a trailing separator: an empty PATH element
// means the current directory to execvp, to the shell and to most tools, so
// the project's own working directory would end up on the search path of
// every command the toolchain runs.
func TestToolchainPathNeverEndsInAnEmptyEntry(t *testing.T) {
	sep := string(os.PathListSeparator)
	tc := &Toolchain{dirs: []string{filepath.FromSlash("/store/a/bin"), filepath.FromSlash("/store/b/bin")}}
	t.Setenv("PATH", "")
	got := tc.Path()
	if strings.HasSuffix(got, sep) || strings.Contains(got, sep+sep) {
		t.Errorf("Path() = %q, which searches the current directory", got)
	}
	for _, entry := range filepath.SplitList(got) {
		if entry == "" {
			t.Errorf("Path() = %q has an empty entry", got)
		}
	}
	t.Setenv("PATH", filepath.FromSlash("/usr/bin"))
	if want := strings.Join(append(tc.PathDirs(), filepath.FromSlash("/usr/bin")), sep); tc.Path() != want {
		t.Errorf("Path() = %q, want %q", tc.Path(), want)
	}
	// A toolchain with no directories and no PATH is empty, not a separator.
	t.Setenv("PATH", "")
	if got := (&Toolchain{}).Path(); got != "" {
		t.Errorf("Path() = %q, want empty", got)
	}
}

// `block lock <tool>` re-resolves the tools it names and keeps the other
// pins. A pin can only be kept if it is still a pin of the same thing: when
// the project-local recipe beside it changed, keeping it would leave the
// lockfile recording the new source fingerprint against artifacts resolved
// from the old recipe — a lockfile that passes every check and installs
// something nobody asked for.
func TestLockDoesNotKeepAPinWhoseSourceChanged(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	const foundry = "[tools.foundry]\nversion = \"1.7\"\n[tools.foundry.source]\ntype = \"github_release\"\nrepo = \"foundry-rs/foundry\"\nasset = \"foundry_v{version}_{os}_{arch}.tar.gz\"\nbin = %s\n"
	const hermes = "[tools.hermes]\nversion = \"1.13\"\n[tools.hermes.source]\ntype = \"github_release\"\nrepo = \"informalsystems/hermes\"\nasset = \"hermes-v{version}-{arch}-{os}.tar.gz\"\nbin = [\"hermes\"]\n[tools.hermes.source.os]\nlinux = \"unknown-linux-gnu\"\ndarwin = \"apple-darwin\"\nwindows = \"pc-windows-msvc\"\n[tools.hermes.source.arch]\namd64 = \"x86_64\"\narm64 = \"aarch64\"\n"
	ctx := context.Background()
	h.manifest(t, fmt.Sprintf(foundry, `["forge", "cast", "anvil", "chisel"]`)+hermes)
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.lockText(t), "chisel") {
		t.Fatal("the first lock did not record the executables")
	}

	// foundry's recipe changes; the command line names only hermes.
	h.manifest(t, fmt.Sprintf(foundry, `["forge", "cast"]`)+hermes)
	h.reset()
	if err := h.Lock(ctx, []string{"hermes"}, false); err != nil {
		t.Fatal(err)
	}
	locked := h.lockText(t)
	if strings.Contains(locked, "chisel") {
		t.Error("the pin was kept although its source changed:\n" + locked)
	}
	l, err := lockfile.Parse([]byte(locked))
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := l.Tool("foundry")
	if !ok {
		t.Fatal("foundry is not in the lockfile")
	}
	if strings.Join(tool.Bin, ",") != "forge,cast" {
		t.Errorf("bin = %v, want the executables the recipe lists now", tool.Bin)
	}
	// And what the lockfile records as the source is the recipe it was
	// actually resolved from, so a later check agrees.
	m, err := manifest.Parse([]byte(fmt.Sprintf(foundry, `["forge", "cast"]`) + hermes))
	if err != nil {
		t.Fatal(err)
	}
	if reasons := Check(m, l, []platform.Platform{h.Platform}); len(reasons) != 0 {
		t.Errorf("the rewritten lockfile is stale: %v", reasons)
	}
}

// A tool that had its own [tools.<name>.source] and now takes the registry's
// is a changed source, the same as one whose source was edited. Comparing
// only in the other direction let the pin the removed source chose keep
// installing: sync saw nothing wrong with it, and status called it ok.
func TestCheckNoticesASourceThatWasRemoved(t *testing.T) {
	t.Parallel()
	local, err := manifest.Parse([]byte("[tools.cometbft]\nversion = \"1.7\"\n[tools.cometbft.source]\ntype = \"github_release\"\nrepo = \"cometbft/cometbft\"\nasset = \"cometbft_{version}_{os}_{arch}.tar.gz\"\nbin = [\"cometbft\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	registryTool, err := manifest.Parse([]byte("[tools]\ncometbft = \"1.7\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	hash := local.Tools[0].Source.Hash()
	locked := func(source string) *lockfile.Lock {
		t.Helper()
		text := "version = 1\n[[tools]]\nname = \"cometbft\"\nconstraint = \"1.7\"\nversion = \"1.7.4\"\nbin = [\"cometbft\"]\n"
		if source != "" {
			text += "source = \"" + source + "\"\n"
		}
		l, err := lockfile.Parse([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	tests := []struct {
		name  string
		m     *manifest.Manifest
		l     *lockfile.Lock
		stale bool
	}{
		{"the source is gone", registryTool, locked(hash), true},
		{"the source is new", local, locked(""), true},
		{"the source is the one it was resolved from", local, locked(hash), false},
		{"there never was one", registryTool, locked(""), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reasons := Check(tt.m, tt.l, nil)
			if tt.stale != (len(reasons) > 0) {
				t.Fatalf("Check() = %v, want stale=%v", reasons, tt.stale)
			}
			if tt.stale && reasons[0] != "cometbft: the source definition changed since block.lock was resolved" {
				t.Errorf("reason = %q", reasons[0])
			}
		})
	}
}

// A channel is a tag the upstream moves, and a lockfile may not record one.
// lock dereferences it and pins the release published for the commit under
// it, whose tag never moves again — so the same lockfile installs the same
// bytes tomorrow, and re-locking is what moves it.
func TestLockPinsAChannelToSomethingThatDoesNotMove(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools.foundry]\nversion = \"nightly\"\n[tools.foundry.source]\ntype = \"github_release\"\nrepo = \"foundry-rs/foundry\"\nasset = \"foundry_v{version}_{os}_{arch}.tar.gz\"\nbin = [\"forge\"]\n[tools.foundry.source.channels.nightly]\nasset = \"foundry_nightly_{os}_{arch}.tar.gz\"\n")
	ctx := context.Background()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	l, err := lockfile.Parse([]byte(h.lockText(t)))
	if err != nil {
		t.Fatal(err)
	}
	pin, _ := l.Tool("foundry")
	if pin.Constraint != "nightly" {
		t.Errorf("constraint = %q, want what block.toml asked for", pin.Constraint)
	}
	// What was asked for floats; what was written down does not.
	if pin.Version == "nightly" || !strings.HasPrefix(pin.Version, "nightly-") {
		t.Fatalf("version = %q, want the tag under the moving one", pin.Version)
	}
	first := pin.Version
	art, ok := pin.Artifact(h.Platform)
	if !ok {
		t.Fatal("no artifact for this platform")
	}
	if !strings.Contains(art.URL, first) {
		t.Errorf("url = %q, want the pinned tag in it", art.URL)
	}
	if art.SHA256 == "" {
		t.Error("a channel pin recorded no checksum")
	}

	// Locking again with the upstream unchanged moves nothing.
	h.reset()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.stdout.String(), "up to date") {
		t.Errorf("second lock said %q", h.stdout)
	}

	// sync installs it, and exec runs it.
	if err := h.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Env(); err != nil {
		t.Errorf("Env() = %v", err)
	}

	// The night moves on: the same constraint resolves to a new pin, and only
	// because lock was asked to.
	h.later()
	h.reset()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	l, err = lockfile.Parse([]byte(h.lockText(t)))
	if err != nil {
		t.Fatal(err)
	}
	moved, _ := l.Tool("foundry")
	if moved.Version == first {
		t.Error("the pin did not move after the upstream retagged")
	}
	if !strings.HasPrefix(moved.Version, "nightly-") {
		t.Errorf("version = %q", moved.Version)
	}
}

// A channel block.toml asks for and the source does not publish is refused by
// name, with the ones it does publish in the message.
func TestLockRefusesAChannelTheSourceDoesNotPublish(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools.foundry]\nversion = \"canary\"\n[tools.foundry.source]\ntype = \"github_release\"\nrepo = \"foundry-rs/foundry\"\nasset = \"foundry_v{version}_{os}_{arch}.tar.gz\"\nbin = [\"forge\"]\n[tools.foundry.source.channels.nightly]\nasset = \"foundry_nightly_{os}_{arch}.tar.gz\"\n")
	err := h.Lock(context.Background(), nil, false)
	if err == nil || !strings.Contains(err.Error(), `publishes no channel "canary" (it has nightly)`) {
		t.Fatalf("Lock() = %v", err)
	}
	if diag.Of(err) != diag.NoSuchChannel {
		t.Errorf("code = %v, want %v", diag.Of(err), diag.NoSuchChannel)
	}
	if _, err := os.Stat(h.LockPath()); err == nil {
		t.Error("a refused lock wrote block.lock")
	}
}

// withToken gives the harness the token the private fixtures accept, on the
// API client and on the fetcher alike — which is how the CLI wires it.
func (h *harness) withToken() {
	c := &github.Client{BaseURL: h.srv.URL + "/t1", HTTP: h.srv.Client(), Token: fakegh.Token}
	h.Releases = c
	h.Fetcher.Credential = fetch.Credential{Host: c.Host(), Token: c.Token}
}

const secretManifest = `[tools.secret]
version = "1"
[tools.secret.source]
type = "github_release"
repo = "example/secret"
asset = "secret_{version}_{os}_{arch}.tar.gz"
bin = ["secret"]
`

// A private repository's asset is pinned with its API URL, which is where a
// download with a token has to go: the browser URL answers a browser session
// alone. A public repository's pin says nothing more than it did — the same
// token in hand or not — so lockfiles of public projects do not churn.
func TestLockRecordsTheAPIURLOfAPrivateAssetOnly(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	h.withToken()
	ctx := context.Background()

	h.manifest(t, secretManifest)
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	lock := h.lockText(t)
	want := "api_url = \"" + h.srv.URL + "/repos/example/secret/releases/assets/"
	if !strings.Contains(lock, want) || !strings.Contains(lock, "url = \""+h.srv.URL+"/download/example/secret/v1.0.0/secret_1.0.0_linux_amd64.tar.gz\"") {
		t.Errorf("lockfile = %s, want the asset's API URL beside its URL", lock)
	}
	if h.stderr.Len() != 0 {
		t.Errorf("stderr = %q, want nothing downloaded for a digest the API published", h.stderr)
	}
	// The fake tools are shell scripts, which Windows cannot install as
	// executables; the E2E suite covers the install there.
	if runtime.GOOS != "windows" {
		h.reset()
		if err := h.Sync(ctx); err != nil {
			t.Fatalf("Sync() with the token = %v", err)
		}
		if !strings.Contains(h.stdout.String(), "secret  1.0.0  installed") {
			t.Errorf("stdout = %q", h.stdout)
		}
	}

	// The same token, a public repository: nothing new in the lockfile.
	h2 := newHarness(t, "/t1")
	h2.withToken()
	h2.manifest(t, "[tools.foo]\nversion = \"1.2\"\n[tools.foo.source]\ntype = \"github_release\"\nrepo = \"example/foo\"\nasset = \"foo_{version}_{os}_{arch}.tar.gz\"\nbin = [\"foo\"]\n")
	if err := h2.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h2.lockText(t), "api_url") {
		t.Errorf("lockfile of a public repository = %s, carries an api_url", h2.lockText(t))
	}
	if runtime.GOOS != "windows" {
		if err := h2.Sync(ctx); err != nil {
			t.Fatalf("Sync() of a public repository with a token = %v", err)
		}
	}
}

// Without a token the private repository does not exist as far as the API
// says, and lock reports that. With a pin already made, a sync without the
// token says what is missing instead of trying a download that would come
// back "not found" — and never sends the token to a host it is not for.
func TestPrivateAssetNeedsTheToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t, "/t1")
	h.manifest(t, secretManifest)
	err := h.Lock(ctx, nil, false)
	if err == nil || diag.Of(err) != diag.UpstreamNotFound {
		t.Fatalf("Lock() without a token = %v (%v), want BLK2003", err, diag.Of(err))
	}

	h.withToken()
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	// The pin is made; now sync without the token.
	h.Fetcher.Credential = fetch.Credential{}
	err = h.Sync(ctx)
	if err == nil || diag.Of(err) != diag.DownloadFailed || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
		t.Fatalf("Sync() without a token = %v (%v), want BLK3001 naming the token", err, diag.Of(err))
	}
	if entries, _ := os.ReadDir(filepath.Join(h.Store.CacheDir(), "sha256")); len(entries) != 0 {
		t.Errorf("%d blobs cached by a refused sync", len(entries))
	}

	// A token for some other host is no token for this one: the lockfile's
	// API URL is on the fake GitHub, and the credential is not.
	h.Fetcher.Credential = fetch.Credential{Host: "api.github.com", Token: "elsewhere"}
	err = h.Sync(ctx)
	if err == nil || !strings.Contains(err.Error(), "no GITHUB_TOKEN (or GH_TOKEN) is set for "+strings.TrimPrefix(h.srv.URL, "http://")) {
		t.Fatalf("Sync() with a token for another host = %v, want the host named", err)
	}
}

// An asset the API already says is larger than block transfers is refused
// at lock time — a pin nothing could install is not worth writing — and one
// that only announces its size when asked for is refused at sync.
func TestOversizedArtifactsAreRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t, "/t1")
	h.manifest(t, "[tools.huge]\nversion = \"1\"\n[tools.huge.source]\ntype = \"github_release\"\nrepo = \"example/huge\"\nasset = \"huge_{version}_{os}_{arch}.tar.gz\"\nbin = [\"huge\"]\n")
	err := h.Lock(ctx, nil, false)
	if err == nil || diag.Of(err) != diag.DownloadTooLarge {
		t.Fatalf("Lock() = %v (%v), want BLK3004", err, diag.Of(err))
	}
	if h.stderr.Len() != 0 {
		t.Errorf("stderr = %q, want no download attempted", h.stderr)
	}
	if _, err := os.Stat(h.LockPath()); err == nil {
		t.Error("a lockfile was written for an artifact that cannot be installed")
	}

	// A lockfile that names the oversized download directly, as one written
	// before the upstream grew would: sync reads the Content-Length and
	// refuses before the body.
	h.manifest(t, "[tools.foo]\nversion = \"1.2\"\n[tools.foo.source]\ntype = \"github_release\"\nrepo = \"example/foo\"\nasset = \"foo_{version}_{os}_{arch}.tar.gz\"\nbin = [\"foo\"]\n")
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	lock := strings.Replace(h.lockText(t), "/download/example/foo/v1.2.0/foo_1.2.0_linux_amd64.tar.gz", "/download/example/huge/v1.0.0/huge_1.0.0_linux_amd64.tar.gz", 1)
	if err := os.WriteFile(h.LockPath(), []byte(lock), 0o600); err != nil {
		t.Fatal(err)
	}
	// The lock of a digest-less asset downloaded it to learn the digest, so
	// the blob is cached under the name the edited lock still carries.
	if err := os.RemoveAll(h.Store.CacheDir()); err != nil {
		t.Fatal(err)
	}
	err = h.Sync(ctx)
	if err == nil || diag.Of(err) != diag.DownloadTooLarge {
		t.Fatalf("Sync() = %v (%v), want BLK3004", err, diag.Of(err))
	}
	if entries, _ := os.ReadDir(h.Store.CacheDir()); len(entries) > 1 {
		t.Errorf("cache = %v, want no partial download left", entries)
	}
}

// foundryManifest is the project-local Foundry recipe the channel scenarios
// use, asking for whatever version says.
func foundryManifest(version string) string {
	return "[tools.foundry]\nversion = \"" + version + "\"\n" +
		"[tools.foundry.source]\ntype = \"github_release\"\nrepo = \"foundry-rs/foundry\"\n" +
		"asset = \"foundry_v{version}_{os}_{arch}.tar.gz\"\nbin = [\"forge\"]\n" +
		"[tools.foundry.source.channels.nightly]\nasset = \"foundry_nightly_{os}_{arch}.tar.gz\"\n"
}

// An upstream that publishes "nightly-<commit>" tags can be asked for one of
// them by name. It is the same channel, resolved without the dereference: the
// pin is what the constraint already said, and no retagging upstream moves it.
func TestLockPinsANamedReleaseOfAChannel(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	ctx := context.Background()

	// Ask for the channel once, to learn a tag the fixture really publishes —
	// the same way a person reads one off the upstream's releases page.
	h.manifest(t, foundryManifest("nightly"))
	if err := h.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	l, err := lockfile.Parse([]byte(h.lockText(t)))
	if err != nil {
		t.Fatal(err)
	}
	floated, _ := l.Tool("foundry")
	tag := floated.Version
	if !strings.HasPrefix(tag, "nightly-") {
		t.Fatalf("version = %q", tag)
	}

	// Now name that release outright, in a project of its own.
	h2 := newHarness(t, "/t1")
	h2.manifest(t, foundryManifest(tag))
	if err := h2.Lock(ctx, nil, false); err != nil {
		t.Fatalf("Lock(%s) = %v", tag, err)
	}
	if h2.stdout.String() != "foundry  locked "+tag+"\nwrote block.lock\n" {
		t.Errorf("stdout = %q", h2.stdout)
	}
	l2, err := lockfile.Parse([]byte(h2.lockText(t)))
	if err != nil {
		t.Fatal(err)
	}
	pin, _ := l2.Tool("foundry")
	if pin.Constraint != tag {
		t.Errorf("constraint = %q, want %q", pin.Constraint, tag)
	}
	if pin.Version != tag {
		t.Errorf("version = %q, want %q", pin.Version, tag)
	}
	art, ok := pin.Artifact(h2.Platform)
	switch {
	case !ok:
		t.Fatal("no artifact for this platform")
	// The asset is the channel's, so it is named after the line and not after
	// a version — a channel release has none.
	case !strings.Contains(art.URL, "/"+tag+"/foundry_nightly_"):
		t.Errorf("url = %q, want the named tag and the channel's asset", art.URL)
	case art.SHA256 == "":
		t.Error("a named channel release recorded no checksum")
	}

	// The night moves on, and this pin does not: that is the whole difference
	// from the floating form, and it holds through a full re-lock.
	h2.later()
	h2.reset()
	if err := h2.Lock(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h2.stdout.String(), "up to date") {
		t.Errorf("a named release moved: %q", h2.stdout)
	}
	// And it installs and runs like any other pin.
	if runtime.GOOS != "windows" {
		if err := h2.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := h2.Env(); err != nil {
			t.Errorf("Env() = %v", err)
		}
	}
}

// A named release is only as good as the tag: one the upstream does not
// publish is a missing release, said as such, and one whose line the recipe
// does not declare is the same refusal an unknown channel earns.
func TestLockRefusesANamedReleaseThatIsNotThere(t *testing.T) {
	t.Parallel()
	const absent = "0000000000000000000000000000000000000000"
	tests := []struct {
		name       string
		constraint string
		code       diag.Code
		contains   string
	}{
		{
			name:       "a commit the upstream never published",
			constraint: "nightly-" + absent,
			code:       diag.UpstreamNotFound,
			contains:   `publishes no release "nightly-` + absent + `"`,
		},
		{
			name:       "a release line the recipe does not declare",
			constraint: "canary-" + absent,
			code:       diag.NoSuchChannel,
			contains:   `publishes no channel "canary" (it has nightly)`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, "/t1")
			h.manifest(t, foundryManifest(tt.constraint))
			err := h.Lock(context.Background(), nil, false)
			if err == nil || !strings.Contains(err.Error(), tt.contains) {
				t.Fatalf("Lock() = %v, want a refusal naming %q", err, tt.contains)
			}
			if diag.Of(err) != tt.code {
				t.Errorf("code = %v, want %v", diag.Of(err), tt.code)
			}
			if _, err := os.Stat(h.LockPath()); err == nil {
				t.Error("a refused lock wrote block.lock")
			}
		})
	}
}

// A constraint that is neither a version nor a shape a channel can have is
// refused by the manifest, before anything is resolved at all.
func TestLockRefusesAnUnparsableChannelConstraint(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	h.offline()
	h.manifest(t, foundryManifest("nightly-"+strings.Repeat("z", 40)))
	err := h.Lock(context.Background(), nil, false)
	if diag.Of(err) != diag.ManifestInvalid {
		t.Fatalf("Lock() = %v, want %s", err, diag.ManifestInvalid)
	}
	if !strings.Contains(err.Error(), "<channel>-<commit>") {
		t.Errorf("err = %v, want it to name the shape that would work", err)
	}
}

// Which platforms a source ships for is in the recipe, so a toolchain that
// cannot be locked is refused before any of it is fetched. Left to
// resolution, the tools before the unsupported one would have been downloaded
// and then thrown away with the lockfile that was never written.
func TestLockChecksEveryPlatformBeforeDownloadingAnything(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "/t1")
	// "foo" sorts before "maconly" and publishes no digest, so locking it
	// costs a download — the one that must not happen here.
	h.manifest(t, "[tools.foo]\nversion = \"1.2\"\n[tools.foo.source]\ntype = \"github_release\"\nrepo = \"example/foo\"\nasset = \"foo_{version}_{os}_{arch}.tar.gz\"\nbin = [\"foo\"]\n"+
		"[tools.maconly]\nversion = \"0.1\"\n[tools.maconly.source]\ntype = \"github_release\"\nrepo = \"example/maconly\"\nasset = \"maconly_{version}_{os}_{arch}.tar.gz\"\nplatforms = [\"darwin/arm64\"]\nbin = [\"maconly\"]\n")
	err := h.Lock(context.Background(), nil, false)
	if diag.Of(err) != diag.PlatformUnsupported {
		t.Fatalf("Lock() = %v, want %s", err, diag.PlatformUnsupported)
	}
	// The message is the one resolution would have produced, word for word.
	const want = "maconly: unsupported platform linux/amd64 (available: darwin/arm64)"
	if err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
	if h.stderr.Len() != 0 {
		t.Errorf("something was downloaded before the refusal: %q", h.stderr)
	}
	// Nothing reached the cache, and no lockfile was written.
	if _, err := os.Stat(h.Fetcher.Dir); !os.IsNotExist(err) {
		t.Errorf("the cache directory exists: %v", err)
	}
	if _, err := os.Stat(h.LockPath()); err == nil {
		t.Error("a refused lock wrote block.lock")
	}
}

// The preflight asks only about the platforms that still need resolving. A
// pin block is keeping already carries its artifacts and never consults the
// source for them, so a recipe that has since stopped claiming a platform
// must not retroactively refuse a lock that would have kept working.
func TestCheckPlatformsSkipsWhatAKeptPinAlreadyCovers(t *testing.T) {
	t.Parallel()
	linux := platform.Platform{OS: "linux", Arch: "amd64"}
	darwin := platform.Platform{OS: "darwin", Arch: "arm64"}
	// A registry tool — no source fingerprint — whose recipe now claims one
	// platform fewer than the lockfile covers.
	narrowed := recipe.Source{
		Type: recipe.TypeGitHubRelease, Repo: "example/foo",
		Asset: "foo_{version}_{os}_{arch}.tar.gz", Platforms: []string{"linux/amd64"}, Bin: []string{"foo"},
	}
	pinned := &lockfile.Tool{
		Name: "foo", Constraint: "1.2", Version: "1.2.0", Bin: []string{"foo"},
		Artifacts: []lockfile.Artifact{
			{Platform: "darwin/arm64", URL: "https://x/a", SHA256: strings.Repeat("a", 64)},
			{Platform: "linux/amd64", URL: "https://x/b", SHA256: strings.Repeat("b", 64)},
		},
	}
	kept := toolPlan{
		tool:  manifest.Tool{Name: "foo", Constraint: version.MustParseConstraint("1.2")},
		src:   narrowed,
		prev:  pinned,
		plats: []platform.Platform{darwin, linux},
	}
	if !kept.keeps() {
		t.Fatal("the plan does not describe a kept pin")
	}
	a := &App{}
	if err := a.checkPlatforms([]toolPlan{kept}); err != nil {
		t.Errorf("checkPlatforms() refused a platform the pin already covers: %v", err)
	}
	// Re-resolving the same tool is a different question, and gets the
	// refusal: nothing would be carried over.
	resolving := kept
	resolving.resolve = true
	err := a.checkPlatforms([]toolPlan{resolving})
	if diag.Of(err) != diag.PlatformUnsupported || !strings.Contains(err.Error(), "foo: unsupported platform darwin/arm64") {
		t.Errorf("checkPlatforms() = %v, want %s", err, diag.PlatformUnsupported)
	}
	// So is a platform the kept pin does not cover yet.
	adding := kept
	adding.prev = &lockfile.Tool{
		Name: "foo", Constraint: "1.2", Version: "1.2.0", Bin: []string{"foo"},
		Artifacts: []lockfile.Artifact{{Platform: "linux/amd64", URL: "https://x/b", SHA256: strings.Repeat("b", 64)}},
	}
	if diag.Of(a.checkPlatforms([]toolPlan{adding})) != diag.PlatformUnsupported {
		t.Error("checkPlatforms() allowed a platform nothing can deliver")
	}
}

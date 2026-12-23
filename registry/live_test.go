//go:build live

// Live registry validation. This is the check that keeps recipes honest as
// upstreams move: it takes each recipe, finds the newest stable release the
// way block does, resolves the artifact for every platform the recipe claims,
// and — for the platform it runs on — downloads it, verifies the checksum,
// unpacks it, and runs the executables the recipe promises.
//
// It only ever fully exercises the platform it is running on, because running
// a binary is the point and a Linux runner cannot run a macOS build. The
// Registry (live) workflow therefore runs this on one runner per platform
// block supports, so every platform in the registry is covered by a real
// download, a real unpack and a real execution rather than by a HEAD request.
//
// It talks to the real internet and downloads hundreds of megabytes, so it is
// behind a build tag and never runs with the unit tests:
//
//	make registry-live                                  # every recipe
//	go test -tags=live -run 'TestLiveRegistry/foundry' ./registry/
//
// A failure here means a recipe stopped matching reality — a renamed asset, a
// moved repository, a dropped platform — which is the only time a human needs
// to touch the registry.
package registry_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/block/internal/diag"
	"github.com/nao1215/block/internal/fetch"
	"github.com/nao1215/block/internal/github"
	"github.com/nao1215/block/internal/platform"
	"github.com/nao1215/block/internal/recipe"
	"github.com/nao1215/block/internal/resolver"
	"github.com/nao1215/block/internal/store"
	"github.com/nao1215/block/internal/version"
	"github.com/nao1215/block/registry"
)

const (
	liveTimeout  = 20 * time.Minute
	probeTimeout = 60 * time.Second
)

func TestLiveRegistry(t *testing.T) {
	reg, err := registry.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	gh := github.NewFromEnv("block/live-test")
	if gh.Token == "" {
		t.Log("GITHUB_TOKEN is unset: the GitHub API rate limit may end this run early")
	}
	// One store for the whole run, so re-running a single tool is cheap.
	root := os.Getenv("BLOCK_LIVE_HOME")
	if root == "" {
		root = filepath.Join(t.TempDir(), "home")
	}
	st := &store.Store{Root: root}
	fetcher := fetch.New(st.CacheDir(), "block/live-test")

	for _, rec := range reg.Recipes() {
		t.Run(rec.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
			defer cancel()

			majors, err := majorLines(ctx, gh, rec.Source)
			if err != nil {
				t.Fatalf("version discovery: %v", err)
			}
			t.Logf("major lines in the repository's tags: %v", majors)

			// Resolved the way `block lock` would for a user who pinned a
			// major line, rather than by demanding the newest tag exactly.
			// The newest line is tried first and older ones after it, because
			// "the newest line has nothing installable yet" is a normal state
			// an upstream passes through — a tag pushed before its release,
			// or a new major published as a pre-release, which block skips by
			// design. A recipe is broken when NO line resolves, and that is
			// what fails here.
			res, c, err := resolveNewestLine(ctx, gh, fetcher, rec.Source, majors)
			if err != nil {
				t.Fatalf("no major line of %s resolves: %v", rec.Source.Repo, err)
			}
			if c.String() != strconv.Itoa(majors[0]) {
				t.Logf("the %d line has no installable release yet; checking %q instead", majors[0], c)
			}
			v := res.Version
			t.Logf("checking %s", v)

			// Every platform the recipe claims must have an artifact that
			// really exists upstream.
			here := platform.Current()
			var mine resolver.Artifact
			missingHere := false
			for _, p := range rec.Source.SupportedPlatforms() {
				art, err := resolver.ArtifactFor(res, rec.Source, p)
				if gap, ok := knownGap(rec.Name, p, v); ok && diag.Of(err) == diag.AssetMissing {
					t.Logf("%s: known upstream gap in %s: %s", p, v, gap.reason)
					if p == here {
						missingHere = true
					}
					continue
				}
				if err != nil {
					t.Errorf("%s: %v", p, err)
					continue
				}
				if p == here {
					mine = art
				}
				if err := head(ctx, art.URL); err != nil {
					t.Errorf("%s: %v", p, err)
					continue
				}
				t.Logf("%s: %s (digest published: %v)", p, art.URL, art.SHA256 != "")
			}
			if missingHere {
				t.Skipf("%s %s has no build for %s, which is a known upstream gap", rec.Name, v, here)
			}
			if mine.URL == "" {
				// Not a gap: the recipe says this upstream ships nothing
				// here, and another leg of the matrix runs on a platform it
				// does ship for. The artifacts for those platforms were
				// checked above.
				t.Skipf("%s ships nothing for %s; it is checked on %s",
					rec.Name, here, strings.Join(platform.Strings(rec.Source.SupportedPlatforms()), ", "))
			}

			// And the artifact for this machine must download, verify,
			// unpack and run.
			var blob, sha string
			var cached bool
			if err := retry(func() error {
				var err error
				blob, sha, cached, err = fetcher.Fetch(ctx, mine.URL, mine.SHA256)
				return err
			}); err != nil {
				t.Fatalf("downloading %s: %v", mine.URL, err)
			}
			t.Logf("downloaded %s (sha256:%s, cached: %v)", filepath.Base(mine.URL), sha, cached)

			dir, err := st.InstallDir(rec.Name, v.String(), sha)
			if err != nil {
				t.Fatalf("install directory: %v", err)
			}
			if err := st.Install(blob, filepath.Base(mine.URL), dir, rec.Source.Bin, rec.Source.StripComponents); err != nil {
				t.Fatalf("installing: %v", err)
			}
			if err := st.Verify(dir, rec.Source.Bin); err != nil {
				t.Fatalf("verifying the install: %v", err)
			}
			// And every executable it promises has to start. This is the
			// part a HEAD request cannot make: the file is here, unpacked,
			// and it is the program the recipe said it would be.
			for _, b := range rec.Source.Bin {
				bin, err := store.BinPath(dir, b)
				if err != nil {
					t.Errorf("bin %q: %v", b, err)
					continue
				}
				probe(t, bin)
			}
		})
	}
}

// upstreamGap is a build an upstream still means to publish but left out of
// some releases. The recipe stays right, so it keeps claiming the platform and
// older versions stay installable there; only the releases named here are
// excused, and only for the asset being absent.
type upstreamGap struct {
	tool, platform string
	// versions is the constraint the gap covers. Keep it as narrow as the
	// evidence: the first release outside it is checked in full again, which
	// is when someone has to look at whether the platform is coming back.
	versions string
	reason   string
}

// upstreamGaps lists them. A platform an upstream has dropped does not belong
// here: remove it from the recipe in block-registry. Delete an entry once a
// newer release carries the build.
var upstreamGaps = []upstreamGap{ //nolint:gochecknoglobals // immutable table
	{
		tool: "agave", platform: "darwin/arm64", versions: "4.5",
		reason: "Anza's v4.5 pipeline still has the Apple silicon build, but v4.5.0 to v4.5.2 were published without it; anza-xyz/agave#17409 moves that build to GitHub Actions",
	},
	{
		tool: "surfpool", platform: "darwin/amd64", versions: "1.11.0",
		reason: "the Intel macOS build of v1.11.0 failed in CI; solana-foundation/surfpool#1038 fixed it and the target is still in the build matrix",
	},
}

// knownGap reports the gap that covers tool v on p, if there is one.
func knownGap(tool string, p platform.Platform, v version.Version) (upstreamGap, bool) {
	for _, g := range upstreamGaps {
		if g.tool == tool && g.platform == p.String() && version.MustParseConstraint(g.versions).Matches(v) {
			return g, true
		}
	}
	return upstreamGap{}, false
}

// majorLines lists the major versions the recipe's tags expose, newest first.
// Pre-release tags are ignored, the way block ignores them.
func majorLines(ctx context.Context, gh *github.Client, src recipe.Source) ([]int, error) {
	tags, err := gh.Tags(ctx, src.Repo, src.EffectiveTagPrefix())
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	var majors []int
	for _, tag := range tags {
		v, ok := src.ParseTag(tag)
		if !ok || v.IsPrerelease() || seen[v.Major] {
			continue
		}
		seen[v.Major] = true
		majors = append(majors, v.Major)
	}
	if len(majors) == 0 {
		return nil, errNoStableRelease
	}
	sort.Sort(sort.Reverse(sort.IntSlice(majors)))
	return majors, nil
}

// resolveNewestLine resolves the newest major line that has something
// installable, and reports which constraint that was.
func resolveNewestLine(ctx context.Context, gh *github.Client, dl resolver.Downloads, src recipe.Source, majors []int) (resolver.Resolution, version.Constraint, error) {
	var last error
	for _, major := range majors {
		c := version.MustParseConstraint(strconv.Itoa(major))
		res, err := resolver.Resolve(ctx, gh, dl, src, c)
		if err == nil {
			return res, c, nil
		}
		last = err
	}
	return resolver.Resolution{}, version.Constraint{}, last
}

var errNoStableRelease = errors.New("no stable release found in the repository's tags")

// head checks that an artifact really exists at the URL the recipe renders,
// without downloading all of it. A failure here should mean "this recipe is wrong",
// so the transient failures of a large CDN are retried first.
func head(ctx context.Context, rawURL string) error {
	if err := fetch.CheckURL(rawURL); err != nil {
		return err
	}
	return retry(func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return err
		}
		// A one-byte ranged GET rather than HEAD: GitHub's asset CDN answers
		// some HEAD requests with a gateway timeout even though the object
		// downloads fine.
		req.Header.Set("Range", "bytes=0-0")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return fmt.Errorf("%s: %w", rawURL, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			return fmt.Errorf("%s: %s", rawURL, resp.Status)
		}
		return nil
	})
}

// retry repeats an upstream call a few times, because a gateway timeout from
// a release CDN is not a broken recipe.
func retry(fn func() error) error {
	const attempts = 4
	var err error
	for i := range attempts {
		if err = fn(); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 2 * time.Second)
	}
	return err
}

// probe runs an installed executable to confirm it is the program the recipe
// promised and that it can start at all. Upstreams disagree about how to ask
// for a version, so the usual spellings are tried in turn, and --help last:
// a supervisor like cosmovisor or a one-shot tool like rlpdump has no version
// to report, and refusing to install it over that would be pedantry rather
// than a check on the recipe.
func probe(t *testing.T, bin string) {
	t.Helper()
	// What each attempt said, kept so that a failure names the reason. "None
	// of them worked" is not something a maintainer can act on: a binary that
	// prints usage and exits 1 is a different problem from one the kernel
	// refuses to start, and only one of the two is the recipe's fault.
	var attempts []string
	for _, args := range [][]string{{"--version"}, {"version"}, {"-version"}, {"--help"}} {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
		cancel()
		if err == nil {
			t.Logf("%s %v: %s", filepath.Base(bin), args, firstLine(out))
			return
		}
		attempts = append(attempts, fmt.Sprintf("%v: %v (%s)", args, err, firstLine(out)))
		// dyld found the file, read it as a program for this machine, and
		// stopped at a library the artifact does not carry. block installs
		// what upstream published, not the libraries it was linked against,
		// so this is the runner's state, not the recipe's: reth's macOS
		// build names one exact Homebrew z3 (libz3.5.3.dylib), and the
		// runner's Homebrew moves past it. A library the artifact should
		// have carried itself is named through @rpath or @loader_path and
		// still fails.
		if lib, ok := missingSystemLibrary(out); ok {
			t.Skipf("%s starts but needs %s, which the runner does not have and block does not install: %v",
				filepath.Base(bin), lib, args)
		}
	}
	t.Errorf("%s: none of --version, version, -version or --help worked:\n  %s",
		filepath.Base(bin), strings.Join(attempts, "\n  "))
}

// missingSystemLibrary reports the library dyld could not load when it is an
// absolute path outside the artifact, such as one under /opt/homebrew. A path
// through @rpath, @loader_path or @executable_path points into the artifact
// itself, so a miss there is the artifact's fault and is not reported.
func missingSystemLibrary(out []byte) (string, bool) {
	const marker = "Library not loaded: "
	i := bytes.Index(out, []byte(marker))
	if i < 0 {
		return "", false
	}
	lib := out[i+len(marker):]
	if j := bytes.IndexAny(lib, " \r\n)"); j >= 0 {
		lib = lib[:j]
	}
	if !bytes.HasPrefix(lib, []byte("/")) {
		return "", false
	}
	return string(lib), true
}

func TestMissingSystemLibrary(t *testing.T) {
	for _, tc := range []struct {
		out  string
		want string
		ok   bool
	}{
		{"dyld[6289]: Library not loaded: /opt/homebrew/opt/z3/lib/libz3.5.3.dylib\n  Referenced from: <...> /tmp/reth\n", "/opt/homebrew/opt/z3/lib/libz3.5.3.dylib", true},
		{"dyld[1]: Library not loaded: @rpath/libfoo.dylib\n", "", false},
		{"dyld[1]: Library not loaded: @loader_path/../lib/libfoo.dylib\n", "", false},
		{"error: unknown flag --version\n", "", false},
		{"", "", false},
	} {
		got, ok := missingSystemLibrary([]byte(tc.out))
		if got != tc.want || ok != tc.ok {
			t.Errorf("missingSystemLibrary(%q) = %q, %v; want %q, %v", tc.out, got, ok, tc.want, tc.ok)
		}
	}
}

func firstLine(b []byte) string {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

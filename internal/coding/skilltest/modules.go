package skilltest

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// mayNotLoad are the words of Go about a module that is not there, when it may load none, and namesModule has its name in one
// of the lines.
const mayNotLoad = "module lookup disabled by GOPROXY=off"

var namesModule = []*regexp.Regexp{
	regexp.MustCompile(`(\S+)@(v\S+): ` + mayNotLoad),
	regexp.MustCompile(`(?m)^go: downloading (\S+) (v\S+)$`),
}

// neededModule makes `go list` name the module and the folder of each package, after what is wrong with it.
const neededModule = "{{with .Error}}{{.Err}}\n{{end}}{{$dir := .Dir}}{{with .Module}}{{with .Replace}}needs {{.Path}} {{.Version}} {{$dir}}{{else}}needs {{.Path}} {{.Version}} {{$dir}}{{end}}{{end}}"

var needs = regexp.MustCompile(`(?m)^needs (\S+) (v\S+) (.+)$`)

// MissingModule is a Go module, with its version, that the checks of these files need at a commit and that a copy would not
// get, because it is not whole on this computer, or "". It takes a second or two, much less than a copy with its packages. As completeSum it compiles nothing,
// and it loads nothing. What it can't find out is no reason against the commit, because the try of the check says it too.
func MissingModule(ctx context.Context, project, commitID string, files []string, place string) (name string, err error) {
	if !slices.ContainsFunc(files, func(name string) bool { return strings.HasSuffix(name, ".go") }) {
		return "", nil
	}
	const longest = time.Minute
	short, stop := context.WithTimeout(ctx, longest)
	defer stop()
	defer func() { _ = takeAway(place) }() // Of no use to the person. The end of the test takes the rest away.
	copied, nothing := filepath.Join(place, "copy"), filepath.Join(place, "nothing")
	if err := errors.Join(os.MkdirAll(copied, 0o700), os.MkdirAll(nothing, 0o700), quietGo(place)); err != nil {
		return "", fmt.Errorf("make a folder to look for modules: %w", err)
	}
	has, err := goFilesOf(short, project, commitID, copied)
	if err != nil {
		return "", ctx.Err() //nolint:nilerr // Git can have only a part of its old files, and the copy says so.
	}
	modules, root, err := (&Supplies{project: project}).findGo(short, copied, slices.Concat(has["go.work"], has["go.mod"]))
	if err != nil || root == "" {
		return "", ctx.Err() //nolint:nilerr // As above.
	}
	for _, work := range has["go.work"] {
		at, err := filepath.Rel(copied, work+".sum")
		if err != nil || slices.Contains(has["go.work.sum"], work+".sum") {
			continue
		}
		if text, err := os.ReadFile(filepath.Join(project, at)); err == nil { //nolint:gosec // G304: of the project.
			if err := os.WriteFile(work+".sum", text, 0o600); err != nil {
				return "", fmt.Errorf("copy %s: %w", at, err)
			}
		}
	}
	roots, packages := goPackages(copied, files)
	for _, at := range roots {
		variables := goVariables(place, nothing, modules, "off")
		_, isUnder := above(at, func(place string) bool { return isFile(copied, place, "go.work") })
		if !isUnder || !inWorkspace(copied, at) { // One above the copy is not the project's.
			variables = append(variables, "GOWORK=off")
		}
		for _, cgo := range []string{"1", "0"} { // Without a C compiler Go takes other files, which can need less.
			cmd := exec.CommandContext(short, filepath.Join(root, "bin", "go"), append([]string{"list", "-e", "-deps", "-test", "-f", neededModule, "--"}, packages[at]...)...) //nolint:gosec // G204: the Go of the project.
			cmd.Dir, cmd.WaitDelay = filepath.Join(copied, filepath.FromSlash(at)), time.Second
			cmd.Env = append(slices.Clone(variables), "CGO_ENABLED="+cgo)
			out, _ := cmd.CombinedOutput() // Its words say more than its exit code.
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			isLacking := false
			if name, isLacking = LacksModule(string(out)); !isLacking {
				name = notWhole(copied, modules, out, slices.Concat(has["go.sum"], sumsOf(has["go.work"])))
			}
			if name == "" {
				break
			}
		}
		if name != "" {
			return name, nil
		}
	}
	return "", nil
}

// LacksModule reports whether a command of Go did not work because a module is not there. The name, with its version, is ""
// when Go does not say it.
func LacksModule(output string) (name string, isLacking bool) {
	if !strings.Contains(output, mayNotLoad) {
		return "", false
	}
	for _, words := range namesModule {
		if found := words.FindStringSubmatch(output); found != nil {
			return found[1] + " " + found[2], true
		}
	}
	return "", true
}

func sumsOf(works []string) []string {
	sums := make([]string, len(works))
	for i, work := range works {
		sums[i] = work + ".sum" // Go added the lines that were missing.
	}
	return sums
}

// notWhole is a module that a package comes from and that supplyModule would not give to the runs.
func notWhole(copied, modules string, listed []byte, sums []string) string {
	hashes := map[string][]string{}
	for _, name := range sums {
		text, _ := os.ReadFile(name) //nolint:gosec // G304: in the copy. Not each go.work has one.
		for _, line := range sumLine.FindAllStringSubmatch(string(text), -1) {
			if line[3] == "" {
				hashes[line[1]+" "+line[2]] = append(hashes[line[1]+" "+line[2]], line[4])
			}
		}
	}
	for _, need := range needs.FindAllStringSubmatch(string(listed), -1) {
		if !isIn(modules, need[3]) || isIn(copied, need[3]) { // It is in the project, such as in its folder vendor.
			continue
		}
		name := need[1] + " " + need[2]
		has, err := os.ReadFile(filepath.Join(modules, "cache", "download", filepath.FromSlash(escaped(need[1])), "@v", escaped(need[2])+".ziphash")) //nolint:gosec // G304: in the module cache.
		if err != nil || !slices.Contains(hashes[name], strings.TrimSpace(string(has))) {
			return name
		}
	}
	return ""
}

// goFilesOf writes the files of a commit that Go reads into a folder, and returns those that say which modules it needs, by
// their base names. A commit where one of them, or vendor, is a link is an error: a link can lead out of the project.
func goFilesOf(ctx context.Context, project, commitID, folder string) (map[string][]string, error) {
	index := folder + ".index"
	defer func() { _ = os.Remove(index) }()
	run := func(in string, args ...string) (string, error) {
		cmd := gitCommand(ctx, project, append([]string{"-c", "filter.lfs.smudge=", "-c", "filter.lfs.process=", "-c", "filter.lfs.required=false"}, args...)...)
		cmd.Env, cmd.Stdin = append(cmd.Env, "GIT_INDEX_FILE="+index), strings.NewReader(in)
		out, err := cmd.Output()
		return string(out), err
	}
	if _, err := run("", "read-tree", commitID); err != nil {
		return nil, err
	}
	listed, err := run("", "ls-files", "-s", "-z", "--", "*.go", "*go.mod", "*go.sum", "*go.work", "*go.work.sum", "*vendor/modules.txt", "vendor", "*/vendor")
	if err != nil {
		return nil, err
	}
	var names strings.Builder
	has := map[string][]string{}
	for line := range strings.SplitSeq(listed, "\x00") {
		about, name, _ := strings.Cut(line, "\t")
		if isInVendor := strings.Contains("/"+name, "/vendor/"); strings.HasPrefix(about, "120") && !isInVendor {
			return nil, errors.New(name + " is a link")
		}
		if !strings.HasPrefix(about, "100") { // Not a file.
			continue
		}
		names.WriteString(name + "\x00")
		if base := filepath.Base(name); !strings.HasSuffix(base, ".go") {
			has[base] = append(has[base], filepath.Join(folder, filepath.FromSlash(name)))
		}
	}
	_, err = run(names.String(), "checkout-index", "-z", "--stdin", "--prefix="+folder+"/")
	return has, err
}

// goVariables are all that a Go outside of the lock gets: it finds no other program, its settings are only these, and it
// takes modules only from this computer. server is the folder where it finds them packed, or "off".
func goVariables(home, nothing, modules, server string) []string {
	return []string{
		"PATH=" + nothing, "HOME=" + home, "TMPDIR=" + nothing, "GOENV=off", "GOTOOLCHAIN=local", "GOFLAGS=-buildvcs=false", "GOVCS=*:off",
		"GOPROXY=" + server, "GOPRIVATE=", "GONOPROXY=none", "GOSUMDB=off", "GOMODCACHE=" + modules, "GOCACHE=" + filepath.Join(home, "cache"),
		"CGO_ENABLED=1", // Without it Go leaves out the files with C, and what they import. It does not compile them here.
	}
}

// quietGo keeps the Go with this home folder from counting how it is used. It does that in a second process, which can still
// write there after Go ended.
func quietGo(home string) error {
	places := []string{".config", "Library/Application Support"} // Linux, macOS.
	errs := make([]error, 0, 2*len(places))
	for _, settings := range places {
		folder := filepath.Join(home, filepath.FromSlash(settings), "go", "telemetry")
		errs = append(errs, os.MkdirAll(folder, 0o700), os.WriteFile(filepath.Join(folder, "mode"), []byte("off"), 0o600))
	}
	return errors.Join(errs...)
}

// packedModules is the folder of the packed modules as a server for Go.
func packedModules(modules string) string {
	server := url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(modules, "cache", "download"))}
	return server.String()
}

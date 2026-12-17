package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDispatch(t *testing.T) {
	for _, command := range strings.Fields("doctor check dflow synth sim sim-prs test netlist clean") {
		got, goal, err := dispatch([]string{command}, false)
		if got != command || goal != command || err != nil {
			t.Errorf("dispatch(%q) = %q, %q, %v", command, got, goal, err)
		}
	}
	if command, goal, err := dispatch([]string{"test", "suite/main_prs_test"}, false); command != "test" || goal != "test" || err != nil {
		t.Fatalf("selected test = %q, %q, %v", command, goal, err)
	}
	for _, args := range [][]string{
		{"other"}, {"check", "FLOW=prs"}, {"test", "main_test", "extra"},
		{"init", "extra"}, {"list"},
	} {
		if _, _, err := dispatch(args, false); err == nil {
			t.Errorf("dispatch(%q) accepted invalid arguments", args)
		}
	}
}

func TestProjectIndependentCommands(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, tc := range []struct {
		arg  string
		want string
	}{
		{"--help", "Usage: aak"},
		{"help", "Usage: aak"},
		{"--version", backendID},
		{"version", backendID},
	} {
		status, out := invoke("--project-dir", missing, tc.arg)
		if status != 0 || !strings.Contains(out, tc.want) {
			t.Errorf("%s: exit %d, output %q", tc.arg, status, out)
		}
	}
}

func TestProjectDir(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if _, err := projectDir(project, false); err == nil {
		t.Fatal("accepted missing project")
	}
	if got, err := projectDir(project, true); err != nil || got != project {
		t.Fatalf("create project = %q, %v", got, err)
	}
	link := filepath.Join(root, "alias")
	if err := os.Symlink(project, link); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, link)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := projectDir(relative, false); err != nil || got != project {
		t.Fatalf("resolve relative symlink = %q, %v", got, err)
	}
	unsafe := filepath.Join(root, "unsafe path")
	if err := os.Mkdir(unsafe, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := projectDir(unsafe, false); err == nil {
		t.Fatal("accepted a project path containing whitespace")
	}
	unsafeAlias := filepath.Join(root, "unsafe-alias")
	if err := os.Symlink(unsafe, unsafeAlias); err != nil {
		t.Fatal(err)
	}
	if _, err := projectDir(filepath.Join(unsafeAlias, "child"), true); err == nil {
		t.Fatal("accepted init beneath a symlink to an unsupported project path")
	}
	if _, err := os.Stat(filepath.Join(unsafe, "child")); !os.IsNotExist(err) {
		t.Fatalf("rejected path was created: %v", err)
	}
}

func TestInitRejectsExistingFiles(t *testing.T) {
	project := t.TempDir()
	config := filepath.Join(project, "aak.toml")
	writeTestFile(t, config, "# existing\n", 0644)
	status, out := invoke("--project-dir", project, "init")
	if status == 0 || !strings.Contains(out, "template file already exists") {
		t.Fatalf("init: exit %d, output %q", status, out)
	}
	data, err := os.ReadFile(config)
	if err != nil || string(data) != "# existing\n" {
		t.Fatalf("existing config = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(project, "src")); !os.IsNotExist(err) {
		t.Fatalf("init created files on conflict: %v", err)
	}
}

func TestInitRejectsLinkedTemplateDirectory(t *testing.T) {
	project := t.TempDir()
	other := t.TempDir()
	if err := os.Symlink(other, filepath.Join(project, "tests")); err != nil {
		t.Fatal(err)
	}
	status, out := invoke("--project-dir", project, "init")
	if status == 0 || !strings.Contains(out, "must be a real directory") {
		t.Fatalf("init: exit %d, output %q", status, out)
	}
	if _, err := os.Stat(filepath.Join(project, "src")); !os.IsNotExist(err) {
		t.Fatalf("rejected init created src: %v", err)
	}
	entries, err := os.ReadDir(other)
	if err != nil || len(entries) != 0 {
		t.Fatalf("linked directory was modified: %v, %v", entries, err)
	}
}

func TestReleaseBackend(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", root)
	want := filepath.Join(root, "aak", "backend", backendID, "Makefile.aak")
	results := make(chan error, 4)
	for i := 0; i < cap(results); i++ {
		go func() {
			path, err := releaseBackend()
			if err == nil && path != want {
				t.Errorf("cached path = %q, want %q", path, want)
			}
			results <- err
		}()
	}
	for i := 0; i < cap(results); i++ {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	data, err := os.ReadFile(want)
	if err != nil || !bytes.Equal(data, backendRules) {
		t.Fatalf("published backend differs from embed: %v", err)
	}
	writeTestFile(t, want, "corrupt rules\n", 0600)
	if _, err := releaseBackend(); err == nil {
		t.Fatal("accepted corrupt cached rules")
	}
}

func TestMakeIntegration(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("GNU Make 4.3+ is required")
	}
	root := t.TempDir()
	project := filepath.Join(root, "project")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("ACT_HOME", filepath.Join(root, "act"))
	t.Setenv("ACT_STD_CMDLINE", "")
	t.Setenv("ACT_PATH", "")
	t.Setenv("MAKEFLAGS", "--just-print")
	poison := filepath.Join(root, "inherited.mk")
	writeTestFile(t, poison, "$(error unexpected inherited makefile)\n", 0644)
	t.Setenv("MAKEFILES", poison)

	call := func(command ...string) (int, string) {
		t.Helper()
		return invoke(append([]string{"--project-dir", project}, command...)...)
	}
	if status, out := call("init"); status != 0 {
		t.Fatalf("init: exit %d, output %s", status, out)
	}
	if _, err := os.Stat(filepath.Join(project, "Makefile.aak")); !os.IsNotExist(err) {
		t.Fatalf("unexpected project Makefile.aak: %v", err)
	}
	// Even if a caller has an unrelated Makefile at the project root,
	// the CLI runs the embedded backend.
	writeTestFile(t, filepath.Join(project, "Makefile"), "$(error unexpected project makefile)\n", 0644)
	bin := filepath.Join(root, "act", "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(bin, "adepend"), "#!/bin/sh\nprintf 'source: %s\\n' \"$PWD/src/main.act\"\n", 0755)
	writeTestFile(t, filepath.Join(bin, "actflat"), `#!/bin/sh
set -eu
test -f aak.toml
if [ "${AAK_TEST_FAIL:-0}" = 1 ]; then
	echo 'actflat rejected the input' >&2
	exit 7
fi
echo checked
`, 0755)

	if _, err := os.Stat(filepath.Join(project, "aak.toml")); err != nil {
		t.Fatalf("init did not create aak.toml: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "aak.config.mk")); !os.IsNotExist(err) {
		t.Fatalf("init created aak.config.mk: %v", err)
	}
	if status, out := call("check"); status != 0 {
		t.Fatalf("check: exit %d, output %s", status, out)
	}
	products, err := filepath.Glob(filepath.Join(project, "build/aak-toml/main/default/*/checked.act"))
	if err != nil || len(products) != 1 {
		t.Fatalf("check outputs = %v, %v", products, err)
	}
	data, err := os.ReadFile(products[0])
	if err != nil || string(data) != "checked\n" {
		t.Fatalf("check product = %q, %v", data, err)
	}
	t.Setenv("AAK_TEST_FAIL", "1")
	if status, out := call("check"); status != 0 {
		t.Fatalf("incremental check: exit %d, output %s", status, out)
	}
	if status, out := call("test", "absent_test"); status != 2 || !strings.Contains(out, "unknown test") {
		t.Fatalf("unknown test: exit %d, output %s", status, out)
	}
	if status, out := call("clean"); status != 0 {
		t.Fatalf("clean: exit %d, output %s", status, out)
	}
	if status, out := call("check"); status != 1 || !strings.Contains(out, "actflat rejected the input") {
		t.Fatalf("failing check: exit %d, output %s", status, out)
	}
}

func TestCleanBuildPath(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("GNU Make 4.3+ is required")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	otherBuild := t.TempDir()
	foreignAAK := filepath.Join(otherBuild, "aak-toml")
	if err := os.Mkdir(foreignAAK, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(foreignAAK, "keep")
	writeTestFile(t, marker, "unrelated\n", 0644)

	for _, kind := range []string{"parent-link", "final-link", "final-file", "directory"} {
		t.Run(kind, func(t *testing.T) {
			project := t.TempDir()
			writeTestFile(t, filepath.Join(project, "aak.toml"), "schema_version = 1\n", 0644)
			build := filepath.Join(project, "build")
			aak := filepath.Join(build, "aak-toml")
			if kind == "parent-link" {
				if err := os.Symlink(otherBuild, build); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Mkdir(build, 0755); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, filepath.Join(build, "unrelated"), "", 0644)
				switch kind {
				case "final-link":
					if err := os.Symlink(foreignAAK, aak); err != nil {
						t.Fatal(err)
					}
				case "final-file":
					writeTestFile(t, aak, "user data\n", 0644)
				case "directory":
					if err := os.Mkdir(aak, 0755); err != nil {
						t.Fatal(err)
					}
					writeTestFile(t, filepath.Join(aak, "product"), "", 0644)
				}
			}

			status, out := invoke("--project-dir", project, "clean")
			if kind == "directory" {
				if status != 0 {
					t.Fatalf("clean: exit %d, output %s", status, out)
				}
				if _, err := os.Lstat(aak); !os.IsNotExist(err) {
					t.Fatalf("build/aak-toml survived clean: %v", err)
				}
				if _, err := os.Stat(filepath.Join(build, "unrelated")); err != nil {
					t.Fatal(err)
				}
			} else {
				if status != 1 || !strings.Contains(out, "must be a real directory") {
					t.Fatalf("unsafe clean: exit %d, output %s", status, out)
				}
				if kind != "parent-link" {
					if _, err := os.Lstat(aak); err != nil {
						t.Fatalf("unsafe build path was removed: %v", err)
					}
				}
			}
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("foreign build output was removed: %v", err)
			}
		})
	}
}

func invoke(args ...string) (int, string) {
	var output bytes.Buffer
	code := run(args, nil, &output, &output)
	return code, output.String()
}

func writeTestFile(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

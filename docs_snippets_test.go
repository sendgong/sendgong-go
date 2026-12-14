package sendgong_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestDocsSnippetsCompile builds every Go snippet in the developer docs
// (apps/sendgong-docs) against this SDK, so a renamed type, field or method
// fails here instead of in a reader's editor. A snippet is a fragment: it is
// compiled inside a function, where the free variables it assumes (ctx, r, w,
// body, id) are undefined and the names it declares may go unused; only
// those two kinds of error are forgiven. A snippet with its own package
// clause is compiled as it is.
func TestDocsSnippetsCompile(t *testing.T) {
	docs, _ := filepath.Abs("../../apps/sendgong-docs/src/content/docs")
	if _, err := os.Stat(docs); err != nil {
		t.Skip("docs not checked out beside the SDK")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain")
	}
	sdk, _ := filepath.Abs(".")
	snippets := goSnippets(t, docs)
	if len(snippets) < 5 {
		t.Fatalf("found %d Go snippets: the extractor is broken", len(snippets))
	}
	dir := t.TempDir()
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module snippets\n\ngo 1.23\n\nrequire github.com/sendgong/sendgong-go v0.0.0\n\nreplace github.com/sendgong/sendgong-go => "+sdk+"\n")
	write("prelude.go", `package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/sendgong/sendgong-go"
)

var (
	_ = context.Background
	_ = errors.Is
	_ = fmt.Println
	_ = log.Println
	_ = http.Error
	_ = os.Getenv
	_ = time.Now
	_ = sendgong.New
)

func main() {}
`)
	where := map[string]string{}
	for i, s := range snippets {
		name := fmt.Sprintf("snippet%02d.go", i)
		where[name] = s.from
		if strings.HasPrefix(strings.TrimSpace(s.code), "package ") {
			sub := filepath.Join(dir, fmt.Sprintf("whole%02d", i))
			_ = os.MkdirAll(sub, 0o755)
			if err := os.WriteFile(filepath.Join(sub, "main.go"), []byte(s.code), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if top := strings.TrimSpace(s.code); strings.HasPrefix(top, "import") || regexp.MustCompile(`(?m)^func `).MatchString(top) {
			// Imports or whole declarations: file level, as a reader would paste them.
			write(name, "package main\n\n"+s.code+"\n")
			continue
		}
		write(name, "package main\n\nimport (\n\t\"context\"\n\t\"errors\"\n\t\"fmt\"\n\t\"log\"\n\t\"net/http\"\n\t\"os\"\n\t\"time\"\n\n\t\"github.com/sendgong/sendgong-go\"\n)\n\nfunc "+strings.TrimSuffix(name, ".go")+"()"+result(s.code))
	}
	cmd := exec.Command(goBin, "build", "-gcflags=-e", "-o", os.DevNull, "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local")
	out, _ := cmd.CombinedOutput()
	forgiven := regexp.MustCompile(`undefined: [a-z][A-Za-z0-9]*$|declared and not used|"[^"]+" imported (as \w+ )?and not used|^#|too many errors`)
	at := regexp.MustCompile(`^\./(snippet\d+\.go)|^(whole\d+)/`)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" || forgiven.MatchString(line) {
			continue
		}
		from := ""
		if m := at.FindStringSubmatch(line); m != nil {
			from = where[m[1]]
		}
		t.Errorf("%s: %s", from, line)
	}
}

type snippet struct{ from, code string }

var returnsValue = regexp.MustCompile(`(?m)^\s*return \S`)

// result wraps a fragment's body: as a func returning error when the
// fragment returns one (return err), else as a func returning nothing.
func result(code string) string {
	if returnsValue.MatchString(code) {
		return " error {\n" + code + "\nreturn nil\n}\n"
	}
	return " {\n" + code + "\n}\n"
}

var fence = regexp.MustCompile("(?m)^([ \t]*)```go[^\n]*\n([\\s\\S]*?)^[ \t]*```[ \t]*$")

// goSnippets are the ```go blocks of every page, dedented (a block in a list
// is indented), with the page and block number they came from.
func goSnippets(t *testing.T, root string) []snippet {
	t.Helper()
	var out []snippet
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(p, ".md") || strings.HasSuffix(p, ".mdx")) {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		for i, m := range fence.FindAllStringSubmatch(string(raw), -1) {
			indent, code := m[1], m[2]
			lines := strings.Split(code, "\n")
			for j, l := range lines {
				lines[j] = strings.TrimPrefix(l, indent)
			}
			out = append(out, snippet{from: fmt.Sprintf("%s #%d", rel, i+1), code: strings.Join(lines, "\n")})
		}
		return nil
	})
	return out
}

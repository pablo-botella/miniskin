package miniskin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pablo-botella/mskblob"
)

// blobProject writes a small project whose bucket uses miniskin::muxblob: a
// couple of embedded items and one blob wired into the mux, the assets and the
// templates. It returns the module root; the content lives in <root>/content.
func blobProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	content := filepath.Join(root, "content")
	app := filepath.Join(content, "app")
	for _, d := range []string{app, filepath.Join(root, "gen")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(content, "root.miniskin.xml"), `<miniskin>
	<bucket-list filename="embed.go" module="content" import="example.com/app/content">
		<bucket src="app" dst="/gen/gen.go" module-name="gen" template="miniskin::muxblob" />
	</bucket-list>
</miniskin>`)
	write(filepath.Join(app, "app.miniskin.xml"), `<miniskin>
	<resource-list urlbase="/app">
		<item type="static" file="app.css" />
		<item type="static" file="about.html" key="/app/about" />
		<item type="static" file="site" key="/app/site" mime="application/manifest+json" />
	</resource-list>
	<resource-list urlbase="/pack" blob-name="site.blob" blob-attach="mux,assets,templates">
		<item type="static" file="logo.png" />
		<item type="static" file="prices.json" key="/pack/prices" />
		<item type="static" file="feed" key="/pack/feed" mime="application/atom+xml" />
		<item type="static,nomux" file="notes.txt" key="/pack/notes" mime="text/plain; charset=utf-8" />
		<item type="html-template,parse" file="page.html" key="/pack/page" template-function-map="Funcs()" />
		<item type="html-template,parse" file="plain.html" key="/pack/plain" />
	</resource-list>
</miniskin>`)
	write(filepath.Join(app, "app.css"), "body{}")
	write(filepath.Join(app, "about.html"), "<p>about</p>")
	write(filepath.Join(app, "site"), `{"name":"x"}`)
	write(filepath.Join(app, "logo.png"), "PNG")
	write(filepath.Join(app, "prices.json"), `{"a":1}`)
	write(filepath.Join(app, "feed"), "<feed/>")
	write(filepath.Join(app, "notes.txt"), "notes")
	write(filepath.Join(app, "page.html"), `<b>{{shout "hi"}}</b>`)
	write(filepath.Join(app, "plain.html"), `<i>plain</i>`)
	return root
}

// generateBlobProject runs the pipeline and the code generation over it.
func generateBlobProject(t *testing.T, root string) *Result {
	t.Helper()
	content := filepath.Join(root, "content")
	ms := MiniskinNew(content, root).SetVerbosity(VerbositySilent)
	result, err := ms.Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := CodegenNew(content, root).GenerateAll(result); err != nil {
		t.Fatalf("GenerateAll: %v", err)
	}
	return result
}

// An item's mime= reaches the blob entry; an item without it stores none, so
// such a blob is what it always was. Template function maps travel in the index
// handed to codegen, since a blob cannot hold a Go expression.
func TestPackBlobsCarriesMimeAndFuncMaps(t *testing.T) {
	root := blobProject(t)
	result := generateBlobProject(t, root)

	if len(result.Buckets) != 1 || len(result.Buckets[0].Blobs) != 1 {
		t.Fatalf("buckets/blobs = %+v", result.Buckets)
	}
	idx := result.Buckets[0].Blobs[0]
	if len(idx.FuncMaps) != 1 || idx.FuncMaps[0] != (BlobFuncMap{Key: "/pack/page", Expr: "Funcs()"}) {
		t.Errorf("FuncMaps = %+v, want just /pack/page → Funcs()", idx.FuncMaps)
	}

	b, err := mskblob.Open(filepath.Join(root, "content", "blob", "site.blob"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	want := map[string]string{
		"/pack/logo.png": "",
		"/pack/prices":   "",
		"/pack/feed":     "application/atom+xml",
		"/pack/notes":    "text/plain; charset=utf-8",
		"/pack/page":     "",
		"/pack/plain":    "",
	}
	if len(b.Items()) != len(want) {
		t.Fatalf("blob has %d entries, want %d", len(b.Items()), len(want))
	}
	for _, it := range b.Items() {
		route := "/pack/" + it.URL
		w, ok := want[route]
		if !ok {
			t.Errorf("unexpected entry %q", route)
			continue
		}
		if it.Mime != w {
			t.Errorf("%s mime = %q, want %q", route, it.Mime, w)
		}
	}
	if it := b.GetByURL("prices"); it == nil || it.Filename != "prices.json" {
		t.Errorf("prices entry = %+v, want filename prices.json", it)
	}
}

// The generated code for an embedded item carries the declared mime, and the one
// the file's extension gives when none is declared.
func TestEmbeddedItemMime(t *testing.T) {
	root := blobProject(t)
	generateBlobProject(t, root)
	gen, err := os.ReadFile(filepath.Join(root, "gen", "gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"/app/app.css", content.FAppAppCss, "text/css; charset=utf-8")`,
		`"/app/about", content.FAppAboutHtml, "text/html; charset=utf-8")`,
		`"/app/site", content.FAppSite, "application/manifest+json")`,
	} {
		if !strings.Contains(string(gen), want) {
			t.Errorf("generated code lacks %s", want)
		}
	}

	// a mime is escaped into the Go string literal it lands in
	if got := goStringBody(`a"b\c`); got != `a\"b\\c` {
		t.Errorf("goStringBody = %s", got)
	}
}

// The real thing: the generated package is compiled into a program that loads
// the blob, registers it and answers requests. Every entry must come out with
// the same Content-Type an embedded item would get — declared, else by its
// file's extension, never by the key it is routed under — and a blob template
// must be parsed with its function map.
func TestBlobGeneratedCodeServes(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles and runs a generated program")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain in PATH")
	}
	root := blobProject(t)
	generateBlobProject(t, root)

	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The program builds against the mskblob version miniskin itself requires,
	// straight from the module cache: nothing is downloaded.
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	var require string
	for _, line := range strings.Split(string(mod), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "github.com/pablo-botella/mskblob" {
			require = f[0] + " " + f[1]
		}
	}
	if require == "" {
		t.Fatal("no mskblob requirement found in go.mod")
	}
	sum, err := os.ReadFile("go.sum")
	if err != nil {
		t.Fatal(err)
	}
	write("go.mod", "module example.com/app\n\ngo 1.26.0\n\nrequire "+require+"\n")
	write("go.sum", string(sum))
	write("gen/funcs.go", `package gen

import (
	"html/template"
	"strings"
)

// Funcs is the function map the blob template /pack/page declares.
func Funcs() template.FuncMap {
	return template.FuncMap{"shout": func(s string) string { return strings.ToUpper(s) + "!" }}
}
`)
	write("main.go", `package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"example.com/app/gen"
	"github.com/pablo-botella/mskblob"
)

func main() {
	mux := http.NewServeMux()
	gen.RegisterEmbededRoutes(mux, nil)
	b, err := mskblob.Load(filepath.Join("content", "blob", gen.SiteBlobFile), gen.SiteBlobID)
	if err != nil {
		fmt.Println("LOAD", err)
		os.Exit(1)
	}
	defer b.Close()
	gen.RegisterMskBlob(mux, b, func(err error) bool { fmt.Println("ERROR", err); return true })

	for _, p := range []string{"/app/app.css", "/app/about", "/app/site",
		"/pack/logo.png", "/pack/prices", "/pack/feed", "/pack/notes"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		fmt.Printf("GET %s %d [%s] %s\n", p, rec.Code, rec.Header().Get("Content-Type"), strings.TrimSpace(rec.Body.String()))
	}
	for _, k := range []string{"/pack/prices", "/pack/feed", "/pack/notes", "/pack/page"} {
		a := gen.GetAsset(k)
		if a == nil {
			fmt.Printf("ASSET %s missing\n", k)
			continue
		}
		fmt.Printf("ASSET %s [%s] tpl=%q %s\n", k, a.Mime, a.Tpl, a.Data)
	}
	for _, k := range []string{"/pack/page", "/pack/plain"} {
		t := gen.GetParsedTemplate(k)
		if t == nil {
			fmt.Printf("TEMPLATE %s missing\n", k)
			continue
		}
		var out bytes.Buffer
		if err := t.Execute(&out, nil); err != nil {
			fmt.Printf("TEMPLATE %s error %v\n", k, err)
			continue
		}
		fmt.Printf("TEMPLATE %s %s\n", k, out.String())
	}
}
`)

	cmd := exec.Command(goBin, "run", ".")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		gen, _ := os.ReadFile(filepath.Join(root, "gen", "gen.go"))
		t.Fatalf("the generated program does not build or run: %v\n%s\n--- gen.go\n%s", err, out, gen)
	}
	want := strings.Join([]string{
		`GET /app/app.css 200 [text/css; charset=utf-8] body{}`,
		`GET /app/about 200 [text/html; charset=utf-8] <p>about</p>`,
		`GET /app/site 200 [application/manifest+json] {"name":"x"}`,
		`GET /pack/logo.png 200 [image/png] PNG`,
		`GET /pack/prices 200 [application/json] {"a":1}`, // by its file, prices.json — not by its key
		`GET /pack/feed 200 [application/atom+xml] <feed/>`,
		`GET /pack/notes 404 [text/plain; charset=utf-8] 404 page not found`, // nomux: not routed
		`ASSET /pack/prices [application/json] tpl="" {"a":1}`,
		`ASSET /pack/feed [application/atom+xml] tpl="" <feed/>`,
		`ASSET /pack/notes [text/plain; charset=utf-8] tpl="" notes`,
		`ASSET /pack/page [text/html; charset=utf-8] tpl="html" <b>{{shout "hi"}}</b>`,
		`TEMPLATE /pack/page <b>HI!</b>`,
		`TEMPLATE /pack/plain <i>plain</i>`,
	}, "\n")
	got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
	if got != want {
		t.Errorf("program output:\n%s\n\nwant:\n%s", got, want)
	}
}

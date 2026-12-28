package miniskin

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// evalBytesLiteral works out the value of an expression goBytesLiteral wrote,
// the way the compiler would: []byte("..." + `...`) or []byte{0x00, ...}.
func evalBytesLiteral(t *testing.T, src string) []byte {
	t.Helper()
	expr, err := parser.ParseExpr(src)
	if err != nil {
		t.Fatalf("not a Go expression: %v\n%s", err, src)
	}
	var str func(e ast.Expr) string
	str = func(e ast.Expr) string {
		switch e := e.(type) {
		case *ast.BasicLit:
			s, err := strconv.Unquote(e.Value)
			if err != nil || e.Kind != token.STRING {
				t.Fatalf("not a string literal: %s", e.Value)
			}
			return s
		case *ast.BinaryExpr:
			if e.Op != token.ADD {
				t.Fatalf("unexpected operator %s", e.Op)
			}
			return str(e.X) + str(e.Y)
		}
		t.Fatalf("unexpected expression %T", e)
		return ""
	}
	switch e := expr.(type) {
	case *ast.CallExpr: // []byte(<string expression>)
		if len(e.Args) != 1 {
			t.Fatalf("conversion with %d arguments", len(e.Args))
		}
		return []byte(str(e.Args[0]))
	case *ast.CompositeLit: // []byte{...}
		out := []byte{}
		for _, el := range e.Elts {
			n, err := strconv.ParseUint(el.(*ast.BasicLit).Value, 0, 8)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, byte(n))
		}
		return out
	}
	t.Fatalf("unexpected literal %T", expr)
	return nil
}

// With no type to go by, the form follows the bytes.
func TestGoBytesLiteral(t *testing.T) {
	const tick = "`"
	tests := []struct {
		name string
		data string
		form string // how the literal must start
	}{
		{"empty", "", "[]byte{}"},
		{"text", "body {\n\tcolor: red;\n}\n", "[]byte(`body {"},
		{"no final newline", "<p>hi</p>", "[]byte(`<p>hi</p>`)"},
		{"unicode", "<p>año · 日本 · 🙂</p>\n", "[]byte(`<p>año"},
		{"go template", `<b>{{.Title}}</b> "quoted" \n` + "\n", "[]byte(`<b>{{.Title}}</b> \"quoted\" \\n\n`)"},
		{"backtick inside", "const a = " + tick + "t" + tick + ";\n", "[]byte(`const a = ` + \"`\" + `t` + \"`\" + `;\n`)"},
		{"backtick first and last", tick + "x" + tick, "[]byte(\"`\" + `x` + \"`\")"},
		{"run of backticks", "a\n" + tick + tick + tick + "go\n", "[]byte(`a\n` + \"```\" + `go\n`)"},
		{"only backticks", tick + tick, "[]byte(\"``\")"},
		{"crlf", "one\r\ntwo\r\n", "[]byte(\"\" +\n\t\"one\\r\\n\" +\n\t\"two\\r\\n\")"},
		{"crlf with backtick", "a" + tick + "\r\n", "[]byte(\"\" +\n\t\"a`\\r\\n\")"},
		{"lone cr", "one\rtwo", "[]byte(\"\" +\n\t\"one\\rtwo\")"},
		{"byte order mark", "\ufeffvar b = 1;\n", "[]byte(\"\" +\n\t\"\\ufeffvar b = 1;\\n\")"},
		{"escape character", "a\x1b[0mb\n", "[]byte(\"\" +\n\t\"a\\x1b[0mb\\n\")"},
		{"nul", "a\x00b", "[]byte{\n\t0x61, 0x00, 0x62,\n}"},
		{"not utf-8", "caf\xe9\n", "[]byte{\n\t0x63, 0x61, 0x66, 0xe9, 0x0a,\n}"},
		{"png header", "\x89PNG\r\n\x1a\n", "[]byte{\n\t0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,\n}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lit := goBytesLiteral([]byte(tt.data), formAuto)
			if !strings.HasPrefix(lit, tt.form) {
				t.Errorf("literal:\n%s\nmust start with:\n%s", lit, tt.form)
			}
			if got := evalBytesLiteral(t, lit); !bytes.Equal(got, []byte(tt.data)) {
				t.Errorf("the literal is worth %q, want %q\n%s", got, tt.data, lit)
			}
		})
	}

	// 40 bytes: 16 per line
	all := make([]byte, 40)
	for i := range all {
		all[i] = byte(200 + i)
	}
	lit := goBytesLiteral(all, formAuto)
	if lines := strings.Split(lit, "\n"); len(lines) != 5 || strings.Count(lines[1], "0x") != 16 || strings.Count(lines[3], "0x") != 8 {
		t.Errorf("hex literal is not 16 bytes per line:\n%s", lit)
	}
	if got := evalBytesLiteral(t, lit); !bytes.Equal(got, all) {
		t.Errorf("hex literal is worth %x, want %x", got, all)
	}
}

// A form that is given is obeyed whatever the bytes look like, and is exact.
func TestGoBytesLiteralForm(t *testing.T) {
	tests := []struct {
		name string
		data string
		form string
		want string
	}{
		{"text stays text", "p{}\n", formText, "[]byte(`p{}\n`)"},
		{"text that is not utf-8 keeps reading as text", "caf\xe9 au lait\n", formText, "[]byte(\"\" +\n\t\"caf\\xe9 au lait\\n\")"},
		{"text with a nul", "a\x00b", formText, "[]byte(\"\" +\n\t\"a\\x00b\")"},
		{"text with crlf", "a\r\n", formText, "[]byte(\"\" +\n\t\"a\\r\\n\")"},
		{"bytes that happen to be text", "GIF89a", formBytes, "[]byte{\n\t0x47, 0x49, 0x46, 0x38, 0x39, 0x61,\n}"},
		{"bytes", "\x89PNG", formBytes, "[]byte{\n\t0x89, 0x50, 0x4e, 0x47,\n}"},
		{"empty text", "", formText, "[]byte{}"},
		{"empty bytes", "", formBytes, "[]byte{}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lit := goBytesLiteral([]byte(tt.data), tt.form)
			if lit != tt.want {
				t.Errorf("literal:\n%s\nwant:\n%s", lit, tt.want)
			}
			if got := evalBytesLiteral(t, lit); !bytes.Equal(got, []byte(tt.data)) {
				t.Errorf("the literal is worth %q, want %q", got, tt.data)
			}
		})
	}
}

// The form comes from the type the item is served with: its mime when
// declared, else its file's extension; the inline attribute overrides both.
func TestInlineForm(t *testing.T) {
	tests := []struct {
		item Item
		want string
	}{
		{Item{File: "page.html"}, formText},
		{Item{File: "APP.CSS"}, formText},
		{Item{File: "app.js"}, formText},
		{Item{File: "data.json"}, formText},
		{Item{File: "site.webmanifest"}, formText},
		{Item{File: "logo.svg"}, formText},
		{Item{File: "notes.md"}, formText},
		{Item{File: "logo.png"}, formBytes},
		{Item{File: "photo.jpg"}, formBytes},
		{Item{File: "favicon.ico"}, formBytes},
		{Item{File: "font.woff2"}, formBytes},
		{Item{File: "font.eot"}, formBytes},
		{Item{File: "doc.pdf"}, formBytes},
		{Item{File: "app.wasm"}, formBytes},
		{Item{File: "old.http"}, formAuto}, // unknown extension: by the bytes
		{Item{File: "site"}, formAuto},
		{Item{File: "site", Mime: "application/manifest+json"}, formText},
		{Item{File: "feed", Mime: "Application/Atom+XML; charset=utf-8"}, formText},
		{Item{File: "data.bin", Mime: "image/png"}, formBytes},
		{Item{File: "data.json", Mime: "application/octet-stream"}, formAuto}, // the declared type wins
		{Item{File: "logo.png", InlineAs: formText}, formText},
		{Item{File: "page.html", InlineAs: formBytes}, formBytes},
		{Item{File: "page.html", Mime: "text/html", InlineAs: formBytes}, formBytes},
	}
	for _, tt := range tests {
		if got := inlineForm(tt.item); got != tt.want {
			t.Errorf("%s mime=%q inline=%q: form %q, want %q", tt.item.File, tt.item.Mime, tt.item.InlineAs, got, tt.want)
		}
	}
}

func TestCheckGoName(t *testing.T) {
	for _, ok := range []string{"portada.go", "home_page.go", "a.go"} {
		if err := checkGoName(ok); err != nil {
			t.Errorf("%q must be accepted: %v", ok, err)
		}
	}
	for _, bad := range []string{"portada", ".go", "sub/portada.go", `sub\portada.go`, "portada_test.go", "_portada.go", ".portada.go", "portada.txt"} {
		if err := checkGoName(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}

// storageOf parses one resource-list tree and returns, by file, where each
// item ended up, plus the warnings raised.
func storageOf(t *testing.T, xrl xmlResourceList) (map[string]Item, []string) {
	t.Helper()
	var warnings []string
	warn := func(format string, args ...any) { warnings = append(warnings, fmt.Sprintf(format, args...)) }
	items, err := parseResourceList(&xrl, "dir", "app.miniskin.xml", nil, "_skin", "*", "", nil, "", storage{kind: storeEmbed}, warn)
	if err != nil {
		t.Fatal(err)
	}
	byFile := map[string]Item{}
	for _, it := range items {
		byFile[it.File] = it
	}
	return byFile, warnings
}

func item(file string) xmlItem { return xmlItem{Type: "static", File: file} }

func TestResourceListStorage(t *testing.T) {
	check := func(t *testing.T, it Item, kind, name string) {
		t.Helper()
		got := storeEmbed
		switch {
		case it.Inline && it.BlobName != "":
			t.Errorf("%s: both inline and in blob %q", it.File, it.BlobName)
		case it.Inline:
			got = storeInline
		case it.BlobName != "":
			got = storeBlob
		}
		gotName := it.GoName
		if got == storeBlob {
			gotName = it.BlobName
		}
		if got != kind || gotName != name {
			t.Errorf("%s: stored as %s %q, want %s %q", it.File, got, gotName, kind, name)
		}
	}

	t.Run("the default is embed", func(t *testing.T) {
		items, warnings := storageOf(t, xmlResourceList{Items: []xmlItem{item("a")}})
		check(t, items["a"], storeEmbed, "")
		if len(warnings) != 0 {
			t.Errorf("warnings: %q", warnings)
		}
	})

	t.Run("blob is inferred from blob-name and cascades", func(t *testing.T) {
		items, warnings := storageOf(t, xmlResourceList{
			BlobName: "site.blob", BlobAttach: "mux", Items: []xmlItem{item("a")},
			ResourceLists: []xmlResourceList{
				{Items: []xmlItem{item("b")}},
				{Type: "blob", Items: []xmlItem{item("c")}},
				{Type: "embed", Items: []xmlItem{item("d")}},
				{Type: "inline", Items: []xmlItem{item("e")}},
			},
		})
		check(t, items["a"], storeBlob, "site.blob")
		check(t, items["b"], storeBlob, "site.blob")
		check(t, items["c"], storeBlob, "site.blob")
		check(t, items["d"], storeEmbed, "")
		check(t, items["e"], storeInline, "")
		if items["b"].BlobAttach != "mux" || items["d"].BlobAttach != "" {
			t.Errorf("blob-attach: b=%q d=%q", items["b"].BlobAttach, items["d"].BlobAttach)
		}
		if len(warnings) != 0 {
			t.Errorf("an explicit type overriding what is inherited is not a contradiction: %q", warnings)
		}
	})

	t.Run("inline cascades, goname too", func(t *testing.T) {
		withName := item("c")
		withName.GoName = "own.go"
		items, warnings := storageOf(t, xmlResourceList{
			Type: "inline", Items: []xmlItem{item("a")},
			ResourceLists: []xmlResourceList{
				{GoName: "portada.go", Items: []xmlItem{item("b"), withName},
					ResourceLists: []xmlResourceList{{Items: []xmlItem{item("d")}}}},
				{Type: "blob", BlobName: "site.blob", Items: []xmlItem{item("e")}},
			},
		})
		check(t, items["a"], storeInline, "")
		check(t, items["b"], storeInline, "portada.go")
		check(t, items["c"], storeInline, "own.go")
		check(t, items["d"], storeInline, "portada.go")
		check(t, items["e"], storeBlob, "site.blob") // said out loud, a blob inside an inline list is fine
		if len(warnings) != 0 {
			t.Errorf("warnings: %q", warnings)
		}
	})

	t.Run("a type that contradicts its attributes warns and stands", func(t *testing.T) {
		tests := []struct {
			name string
			xrl  xmlResourceList
			kind string
			warn string
		}{
			{"inline with blob-name", xmlResourceList{Type: "inline", BlobName: "x.blob"}, storeInline, `type="inline"> also has blob- attributes`},
			{"embed with blob-attach", xmlResourceList{Type: "embed", BlobAttach: "mux"}, storeEmbed, `type="embed"> also has blob- attributes`},
			{"blob without blob-name", xmlResourceList{Type: "blob"}, storeEmbed, `type="blob"> has no blob-name`},
			{"goname without inline", xmlResourceList{GoName: "x.go"}, storeEmbed, `goname="x.go"> is not type="inline"`},
			{"goname on a blob", xmlResourceList{BlobName: "x.blob", GoName: "x.go"}, storeBlob, `goname="x.go"> is not type="inline"`},
		}
		for _, tt := range tests {
			tt.xrl.Items = []xmlItem{item("a")}
			items, warnings := storageOf(t, tt.xrl)
			name := ""
			if tt.kind == storeBlob {
				name = tt.xrl.BlobName
			}
			check(t, items["a"], tt.kind, name)
			if len(warnings) != 1 || !strings.Contains(warnings[0], tt.warn) || !strings.Contains(warnings[0], "app.miniskin.xml") {
				t.Errorf("%s: warnings %q, want one about %q naming the catalog", tt.name, warnings, tt.warn)
			}
		}

		stray := item("a")
		stray.GoName = "x.go"
		items, warnings := storageOf(t, xmlResourceList{Items: []xmlItem{stray}})
		check(t, items["a"], storeEmbed, "")
		if len(warnings) != 1 || !strings.Contains(warnings[0], `item "a" has goname="x.go" outside`) {
			t.Errorf("item goname outside inline: %q", warnings)
		}

		forced := item("a")
		forced.Inline = "bytes"
		items, warnings = storageOf(t, xmlResourceList{Items: []xmlItem{forced}})
		check(t, items["a"], storeEmbed, "")
		if len(warnings) != 1 || !strings.Contains(warnings[0], `item "a" has inline="bytes" outside`) || items["a"].InlineAs != "" {
			t.Errorf("item inline outside inline: %q (InlineAs %q)", warnings, items["a"].InlineAs)
		}
		items, warnings = storageOf(t, xmlResourceList{Type: "inline", Items: []xmlItem{forced}})
		if len(warnings) != 0 || items["a"].InlineAs != formBytes {
			t.Errorf("item inline in an inline list: InlineAs %q, warnings %q", items["a"].InlineAs, warnings)
		}
	})

	t.Run("what cannot be understood is an error", func(t *testing.T) {
		bad := item("a")
		bad.GoName = "sub/x.go"
		unknown := item("a")
		unknown.Inline = "hex"
		for _, xrl := range []xmlResourceList{
			{Type: "inlined"},
			{Type: "inline,embed"},
			{Type: "inline", GoName: "portada"},
			{Type: "inline", Items: []xmlItem{bad}},
			{Type: "inline", Items: []xmlItem{unknown}},
			{Items: []xmlItem{unknown}},
			// blob by implication inside an inline list: which one was meant?
			{Type: "inline", ResourceLists: []xmlResourceList{{BlobName: "x.blob"}}},
			{Type: "inline", ResourceLists: []xmlResourceList{{BlobAttach: "mux"}}},
			{Type: "inline", ResourceLists: []xmlResourceList{{ResourceLists: []xmlResourceList{{PreserveBlobID: "x"}}}}},
		} {
			_, err := parseResourceList(&xrl, "dir", "app.miniskin.xml", nil, "_skin", "*", "", nil, "", storage{kind: storeEmbed}, func(string, ...any) {})
			if err == nil || !strings.Contains(err.Error(), "app.miniskin.xml") {
				t.Errorf("type=%q goname=%q: want an error naming the catalog, got %v", xrl.Type, xrl.GoName, err)
			}
		}
	})
}

// inlineProject writes a project with three buckets, one per built-in preset:
//
//	alone  miniskin::mux      everything inline — the package must stand on its own
//	mixed  miniskin::muxblob  embedded, inline and blob items side by side
//	plain  the default        embedded and inline items side by side
//
// It returns the module root and the bytes every inline file must come out with.
func inlineProject(t *testing.T) (root string, files map[string][]byte) {
	t.Helper()
	root = t.TempDir()
	content := filepath.Join(root, "content")
	files = map[string][]byte{}
	write := func(rel, data string) {
		t.Helper()
		path := filepath.Join(content, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		files[rel] = []byte(data)
	}
	for _, d := range []string{"alone", "mixed", "plain"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const tick = "`"

	write("root.miniskin.xml", `<miniskin>
	<globals>
		<var name="who" value="World" />
	</globals>
	<bucket-list filename="embed.go" module="content" import="example.com/app/content">
		<bucket src="alone" dst="/alone/gen.go" module-name="alone" template="miniskin::mux" />
		<bucket src="mixed" dst="/mixed/gen.go" module-name="mixed" template="miniskin::muxblob" />
		<bucket src="plain" dst="/plain/gen.go" module-name="plain" />
	</bucket-list>
</miniskin>`)

	write("alone/alone.miniskin.xml", `<miniskin>
	<resource-list urlbase="/alone" type="inline">
		<item type="static" file="app.css" />
		<item type="static" file="page.html" src="page_src.html" key="/alone/page" />
		<item type="static" file="logo.png" goname="images.go" />
		<item type="static" file="again.css" goname="gen.go" />
		<item type="response" file="old.http" key="/alone/old" />
		<item type="static,nomux" file="notes.txt" key="/alone/notes" />
		<item type="static" file="latin.txt" />
		<item type="static" file="feed" key="/alone/feed" mime="application/atom+xml" />
		<item type="static" file="tiny.gif" goname="images.go" />
		<item type="static" file="raw.css" inline="bytes" />
		<item type="static" file="mark.png" inline="text" />
		<item type="html-template,parse" file="hello.html" key="/alone/hello" />
		<resource-list src="deep" urlbase="/alone/deep" goname="deep.go">
			<item type="static" file="a.js" />
			<item type="static" file="b.js" />
			<item type="static" file="icon.png" goname="images.go" />
		</resource-list>
	</resource-list>
</miniskin>`)
	write("alone/app.css", "body {\n\tcolor: red;\n}\n")
	write("alone/page_src.html", "<p>Hello <%%who%%></p>\r\n<code>"+tick+"x"+tick+"</code>\r\n")
	write("alone/logo.png", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\xff\xfe\x00\x01 and more than sixteen bytes")
	write("alone/again.css", "p{}")
	write("alone/old.http", "301 Moved Permanently\nLocation: https://www.example.com/new\n\n")
	write("alone/notes.txt", "a "+tick+"tick"+tick+" and "+tick+tick+tick+"three"+tick+tick+tick+"\n")
	write("alone/hello.html", "<b>{{.}}</b>\n")
	write("alone/latin.txt", "caf\xe9 au lait\n")
	write("alone/feed", "<feed/>\n")
	write("alone/tiny.gif", "GIF89a")
	write("alone/raw.css", "a{}")
	write("alone/mark.png", "not really a png\n")
	write("alone/deep/a.js", "const a = "+tick+"t"+tick+";\r\n")
	write("alone/deep/b.js", "\ufeffvar b = 1; // año\n")
	write("alone/deep/icon.png", "\x00\x01\x02")

	write("mixed/mixed.miniskin.xml", `<miniskin>
	<resource-list urlbase="/mixed">
		<item type="static" file="embedded.css" />
		<resource-list urlbase="/mixed" type="inline">
			<item type="static" file="inlined.css" />
		</resource-list>
	</resource-list>
	<resource-list urlbase="/pack" blob-name="site.blob" blob-attach="mux">
		<item type="static" file="blobbed.css" />
	</resource-list>
</miniskin>`)
	write("mixed/embedded.css", "e{}")
	write("mixed/inlined.css", "i{}\n")
	write("mixed/blobbed.css", "b{}")

	write("plain/plain.miniskin.xml", `<miniskin>
	<resource-list urlbase="/plain">
		<item type="static" file="embedded.txt" />
	</resource-list>
	<resource-list urlbase="/plain" type="inline" goname="texts.go">
		<item type="static" file="inlined.txt" />
		<item type="parse" file="greet.html" key="/plain/greet" />
	</resource-list>
</miniskin>`)
	write("plain/embedded.txt", "embedded")
	write("plain/inlined.txt", "inlined\n")
	write("plain/greet.html", "Hi {{.}}")
	return root, files
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInlineGeneratedFiles(t *testing.T) {
	root, _ := inlineProject(t)
	content := filepath.Join(root, "content")
	ms := MiniskinNew(content, root).SetVerbosity(VerbositySilent)
	result, err := ms.Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("warnings: %q", result.Warnings)
	}
	if err := CodegenNew(content, root).GenerateAll(result); err != nil {
		t.Fatalf("GenerateAll: %v", err)
	}

	// the embed file holds the embedded items only
	embed := readFile(t, filepath.Join(content, "embed.go"))
	for _, want := range []string{"//go:embed mixed/embedded.css", "//go:embed plain/embedded.txt"} {
		if !strings.Contains(embed, want) {
			t.Errorf("embed.go lacks %q:\n%s", want, embed)
		}
	}
	for _, not := range []string{"alone/", "inlined", "greet", "blobbed"} {
		if strings.Contains(embed, not) {
			t.Errorf("embed.go must not mention %q:\n%s", not, embed)
		}
	}

	// a bucket with nothing embedded does not import the content package
	alone := readFile(t, filepath.Join(root, "alone", "gen.go"))
	if strings.Contains(alone, "example.com/app/content") || strings.Contains(alone, "content.F") {
		t.Errorf("alone/gen.go must not depend on the content package:\n%s", alone)
	}
	for _, want := range []string{
		"var FAloneAppCss = []byte(`body {",
		"var FAloneAgainCss = []byte(`p{}`)", // goname naming the dst file itself
		"var FAlonePageHtml = []byte(`<p>Hello World</p>\n<code>` + \"`\" + `x` + \"`\" + `</code>\n`)", // processed from page_src.html
		"var FAloneNotesTxt = []byte(`a ` + \"`\" + `tick` + \"`\" + ` and ` + \"```\" + `three` + \"```\" + `\n`)",
		"var FAloneLatinTxt = []byte(\"\" +\n\t\"caf\\xe9 au lait\\n\")", // a text type that is not UTF-8 still reads as text
		"var FAloneFeed = []byte(`<feed/>\n`)",
		"var FAloneRawCss = []byte{\n\t0x61, 0x7b, 0x7d,\n}", // inline="bytes"
		"var FAloneMarkPng = []byte(`not really a png\n`)",   // inline="text"
		`serveStatic(mux, "/alone/app.css", FAloneAppCss, "text/css; charset=utf-8")`,
		`serveResponse(mux, "/alone/old", FAloneOldHttp)`,
		`"/alone/notes": {Data: FAloneNotesTxt, Mime: "text/plain; charset=utf-8"},`,
		`.Parse(string(FAloneHelloHtml))`,
	} {
		if !strings.Contains(alone, want) {
			t.Errorf("alone/gen.go lacks %q:\n%s", want, alone)
		}
	}
	for _, not := range []string{"FAloneLogoPng =", "FAloneDeepAJs =", "FAloneDeepIconPng ="} {
		if strings.Contains(alone, not) {
			t.Errorf("alone/gen.go must not declare %q: it has a goname", not)
		}
	}

	// goname files: one per name, in the folder and the package of the dst
	images := readFile(t, filepath.Join(root, "alone", "images.go"))
	if !strings.HasPrefix(images, "// Code generated by miniskin; DO NOT EDIT.\n\npackage alone\n\n// FAloneLogoPng holds alone/logo.png.\nvar FAloneLogoPng = []byte{\n\t0x89, 0x50, 0x4e, 0x47,") ||
		!strings.Contains(images, "var FAloneDeepIconPng = []byte{\n\t0x00, 0x01, 0x02,\n}\n") ||
		!strings.Contains(images, "var FAloneTinyGif = []byte{\n\t0x47, 0x49, 0x46, 0x38, 0x39, 0x61,\n}\n") { // a binary type, though the bytes are text
		t.Errorf("alone/images.go:\n%s", images)
	}
	deep := readFile(t, filepath.Join(root, "alone", "deep.go"))
	if !strings.Contains(deep, "var FAloneDeepAJs = []byte(\"\" +\n\t\"const a = `t`;\\r\\n\")") ||
		!strings.Contains(deep, "var FAloneDeepBJs = []byte(\"\" +\n\t\"\\ufeffvar b = 1; // año\\n\")") ||
		strings.Contains(deep, "IconPng") {
		t.Errorf("alone/deep.go:\n%s", deep)
	}

	// mixed buckets keep the import and use each variable where it lives
	mixed := readFile(t, filepath.Join(root, "mixed", "gen.go"))
	for _, want := range []string{
		`"example.com/app/content"`,
		`serveStatic(mux, "/mixed/embedded.css", content.FMixedEmbeddedCss, "text/css; charset=utf-8")`,
		`serveStatic(mux, "/mixed/inlined.css", FMixedInlinedCss, "text/css; charset=utf-8")`,
		"var FMixedInlinedCss = []byte(`i{}\n`)",
	} {
		if !strings.Contains(mixed, want) {
			t.Errorf("mixed/gen.go lacks %q:\n%s", want, mixed)
		}
	}
	plain := readFile(t, filepath.Join(root, "plain", "gen.go"))
	for _, want := range []string{`Data: content.FPlainEmbeddedTxt,`, `Data: FPlainInlinedTxt,`, `.Parse(string(FPlainGreetHtml))`} {
		if !strings.Contains(plain, want) {
			t.Errorf("plain/gen.go lacks %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "FPlainInlinedTxt =") {
		t.Errorf("plain/gen.go must leave the literals to texts.go:\n%s", plain)
	}
	if texts := readFile(t, filepath.Join(root, "plain", "texts.go")); !strings.Contains(texts, "package plain\n") ||
		!strings.Contains(texts, "var FPlainInlinedTxt = []byte(`inlined\n`)") || !strings.Contains(texts, "var FPlainGreetHtml = []byte(`Hi {{.}}`)") {
		t.Errorf("plain/texts.go:\n%s", texts)
	}
}

func TestInlineWarningsReachTheResultAndTheLog(t *testing.T) {
	root, _ := inlineProject(t)
	content := filepath.Join(root, "content")
	catalog := filepath.Join(content, "plain", "plain.miniskin.xml")
	xml := strings.Replace(readFile(t, catalog), `type="inline" goname="texts.go"`, `type="inline" goname="texts.go" blob-name="x.blob"`, 1)
	if err := os.WriteFile(catalog, []byte(xml), 0o644); err != nil {
		t.Fatal(err)
	}

	var log bytes.Buffer
	ms := MiniskinNew(content, root)
	ms.Output = &log
	result, err := ms.Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], `type="inline"> also has blob- attributes`) || !strings.Contains(result.Warnings[0], catalog) {
		t.Errorf("warnings: %q", result.Warnings)
	}
	if !strings.Contains(log.String(), "WARNING: "+result.Warnings[0]) {
		t.Errorf("the warning must be in the log:\n%s", log.String())
	}
	// the type stands: nothing was packed
	if _, err := os.Stat(filepath.Join(content, "blob", "x.blob")); err == nil {
		t.Error("type=\"inline\" must win over blob-name: no blob expected")
	}
	for _, br := range result.Buckets {
		if len(br.Blobs) != 0 && br.Bucket.ModuleName == "plain" {
			t.Errorf("plain must have no blobs: %v", br.Blobs)
		}
	}
}

func TestInlineGoNameTakenByAnotherBucket(t *testing.T) {
	root, _ := inlineProject(t)
	content := filepath.Join(root, "content")
	// two buckets generating into the same folder, both asking for shared.go
	rootXML := filepath.Join(content, "root.miniskin.xml")
	xml := strings.Replace(readFile(t, rootXML), `dst="/plain/gen.go" module-name="plain"`, `dst="/mixed/plain.go" module-name="mixed"`, 1)
	if err := os.WriteFile(rootXML, []byte(xml), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ file, old, new string }{
		{"plain/plain.miniskin.xml", `goname="texts.go"`, `goname="shared.go"`},
		{"mixed/mixed.miniskin.xml", `urlbase="/mixed" type="inline"`, `urlbase="/mixed" type="inline" goname="shared.go"`},
	} {
		path := filepath.Join(content, filepath.FromSlash(c.file))
		if err := os.WriteFile(path, []byte(strings.Replace(readFile(t, path), c.old, c.new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	result, err := MiniskinNew(content, root).SetVerbosity(VerbositySilent).Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	err = CodegenNew(content, root).GenerateAll(result)
	if err == nil || !strings.Contains(err.Error(), `goname "shared.go"`) {
		t.Errorf("two buckets writing the same goname file must be an error, got %v", err)
	}
}

// The real thing: the generated packages are compiled into a program that
// serves and reads every inline item, and each must come out byte for byte as
// the file miniskin produced. Then the all-inline package is copied alone into
// another module, with no content folder at all, and must still build and run.
func TestInlineGeneratedCodeRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles and runs generated programs")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain in PATH")
	}
	root, files := inlineProject(t)
	content := filepath.Join(root, "content")
	result, err := MiniskinNew(content, root).SetVerbosity(VerbositySilent).Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := CodegenNew(content, root).GenerateAll(result); err != nil {
		t.Fatalf("GenerateAll: %v", err)
	}
	// page.html is generated from page_src.html: what is on disk is the truth
	page, err := os.ReadFile(filepath.Join(content, "alone", "page.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), "<p>Hello World</p>") {
		t.Fatalf("page.html was not processed as expected: %q", page)
	}
	files["alone/page.html"] = page

	write := func(dir, name, data string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(dir string) string {
		t.Helper()
		cmd := exec.Command(goBin, "run", ".")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("the generated program does not build or run: %v\n%s", err, out)
		}
		return strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
	}
	compare := func(got string, want []string) {
		t.Helper()
		if w := strings.Join(want, "\n"); got != w {
			t.Errorf("program output:\n%s\n\nwant:\n%s", got, w)
		}
	}

	// --- the whole project: the three presets together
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
	sum, err := os.ReadFile("go.sum")
	if err != nil {
		t.Fatal(err)
	}
	write(root, "go.mod", "module example.com/app\n\ngo 1.26.0\n\nrequire "+require+"\n")
	write(root, "go.sum", string(sum))
	const aloneChecks = `
	mux := http.NewServeMux()
	alone.RegisterEmbededRoutes(mux, nil)
	for _, p := range []string{"/alone/app.css", "/alone/page", "/alone/logo.png", "/alone/again.css",
		"/alone/deep/a.js", "/alone/deep/b.js", "/alone/deep/icon.png", "/alone/old", "/alone/notes",
		"/alone/latin.txt", "/alone/feed", "/alone/tiny.gif", "/alone/raw.css", "/alone/mark.png"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		fmt.Printf("GET %s %d [%s] %s %q\n", p, rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Location"), rec.Body.String())
	}
	fmt.Printf("ASSET /alone/notes %q\n", alone.GetAsset("/alone/notes").Data)
	fmt.Printf("TEMPLATES /alone/hello %q\n", alone.Templates["/alone/hello"])
	var out bytes.Buffer
	alone.GetParsedTemplate("/alone/hello").Execute(&out, "you")
	fmt.Printf("PARSED /alone/hello %q\n", out.String())
`
	write(root, "main.go", `package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"example.com/app/alone"
	"example.com/app/mixed"
	"example.com/app/plain"
	"github.com/pablo-botella/mskblob"
)

func main() {`+aloneChecks+`
	mmux := http.NewServeMux()
	mixed.RegisterEmbededRoutes(mmux, nil)
	b, err := mskblob.Load(filepath.Join("content", "blob", mixed.SiteBlobFile), mixed.SiteBlobID)
	if err != nil {
		fmt.Println("LOAD", err)
		os.Exit(1)
	}
	defer b.Close()
	mixed.RegisterMskBlob(mmux, b, func(err error) bool { fmt.Println("ERROR", err); return true })
	for _, p := range []string{"/mixed/embedded.css", "/mixed/inlined.css", "/pack/blobbed.css"} {
		rec := httptest.NewRecorder()
		mmux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		fmt.Printf("GET %s %d %q\n", p, rec.Code, rec.Body.String())
	}

	for _, k := range []string{"/plain/embedded.txt", "/plain/inlined.txt"} {
		fmt.Printf("PLAIN %s %q\n", k, plain.Get(k).Data)
	}
	out.Reset()
	plain.GetParsedTemplate("/plain/greet").Execute(&out, "you")
	fmt.Printf("PLAIN parsed %q\n", out.String())
}
`)
	q := func(rel string) string { return fmt.Sprintf("%q", files[rel]) }
	wantAlone := []string{
		`GET /alone/app.css 200 [text/css; charset=utf-8]  ` + q("alone/app.css"),
		`GET /alone/page 200 [text/html; charset=utf-8]  ` + q("alone/page.html"),
		`GET /alone/logo.png 200 [image/png]  ` + q("alone/logo.png"),
		`GET /alone/again.css 200 [text/css; charset=utf-8]  ` + q("alone/again.css"),
		`GET /alone/deep/a.js 200 [application/javascript]  ` + q("alone/deep/a.js"),
		`GET /alone/deep/b.js 200 [application/javascript]  ` + q("alone/deep/b.js"),
		`GET /alone/deep/icon.png 200 [image/png]  ` + q("alone/deep/icon.png"),
		`GET /alone/old 301 [] https://www.example.com/new ""`,
		`GET /alone/notes 404 [text/plain; charset=utf-8]  "404 page not found\n"`, // nomux: not routed
		`GET /alone/latin.txt 200 [text/plain; charset=utf-8]  ` + q("alone/latin.txt"),
		`GET /alone/feed 200 [application/atom+xml]  ` + q("alone/feed"),
		`GET /alone/tiny.gif 200 [image/gif]  ` + q("alone/tiny.gif"),
		`GET /alone/raw.css 200 [text/css; charset=utf-8]  ` + q("alone/raw.css"),
		`GET /alone/mark.png 200 [image/png]  ` + q("alone/mark.png"),
		`ASSET /alone/notes ` + q("alone/notes.txt"),
		`TEMPLATES /alone/hello ` + q("alone/hello.html"),
		`PARSED /alone/hello "<b>you</b>\n"`,
	}
	compare(run(root), append(append([]string{}, wantAlone...),
		`GET /mixed/embedded.css 200 "e{}"`,
		`GET /mixed/inlined.css 200 "i{}\n"`,
		`GET /pack/blobbed.css 200 "b{}"`,
		`PLAIN /plain/embedded.txt "embedded"`,
		`PLAIN /plain/inlined.txt "inlined\n"`,
		`PLAIN parsed "Hi you"`,
	))

	// --- the all-inline package on its own: only its .go files travel
	export := t.TempDir()
	entries, err := os.ReadDir(filepath.Join(root, "alone"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
		write(export, "alone/"+e.Name(), readFile(t, filepath.Join(root, "alone", e.Name())))
	}
	if got := strings.Join(names, " "); got != "deep.go gen.go images.go" {
		t.Errorf("files generated for the alone bucket: %s", got)
	}
	write(export, "go.mod", "module example.com/export\n\ngo 1.26.0\n")
	write(export, "main.go", `package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"

	"example.com/export/alone"
)

func main() {`+aloneChecks+`}
`)
	compare(run(export), wantAlone)
}

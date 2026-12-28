package miniskin

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Where the items of a resource-list are stored: its type attribute.
const (
	storeEmbed  = "embed"  // a //go:embed variable in the content package (the default)
	storeBlob   = "blob"   // an external .blob file (inferred from blob-name)
	storeInline = "inline" // a Go literal in the module's own .go files
)

// storage is where the items of a resource-list end up. It cascades down the
// nested resource-lists.
type storage struct {
	kind           string // storeEmbed, storeBlob or storeInline
	blobName       string
	preserveBlobID string
	blobAttach     string
	goName         string
}

// warnFunc reports something that is suspicious but does not stop the build.
type warnFunc func(format string, args ...any)

// xmlWhere names the catalog a warning or an error is about.
func xmlWhere(xmlFile string) string {
	if xmlFile == "" {
		return "resource-list declared in the bucket"
	}
	return xmlFile
}

// resolveStorage works out where the items of xrl go, from its own type and
// blob- attributes and from what its parent resolved to.
//
// An explicit type wins. Without one, a blob-name on the list itself means
// "blob"; otherwise the list goes where its parent goes. A type that
// contradicts the attributes next to it is reported with warn and the type
// stands; type="blob" with no blob-name to pack into falls back to embed.
//
// One contradiction is an error: blob- attributes, with no type, on a list
// nested in an inline one. The parent said "literals" and the child says
// "blob" only by implication, so there is no telling which was meant.
func resolveStorage(xrl *xmlResourceList, parent storage, xmlFile string, warn warnFunc) (storage, error) {
	st := parent
	st.blobName = cascadeMux(parent.blobName, xrl.BlobName)
	st.preserveBlobID = cascadeMux(parent.preserveBlobID, xrl.PreserveBlobID)
	st.blobAttach = cascadeMux(parent.blobAttach, xrl.BlobAttach)
	st.goName = cascadeMux(parent.goName, xrl.GoName)

	ownBlob := xrl.BlobName != "" || xrl.PreserveBlobID != "" || xrl.BlobAttach != ""
	switch xrl.Type {
	case "":
		if ownBlob && parent.kind == storeInline {
			return st, fmt.Errorf("%s: a <resource-list> with blob- attributes is nested in a type=\"inline\" one: write type=\"blob\" on it to pack it into a blob, or remove the blob- attributes", xmlWhere(xmlFile))
		}
		if xrl.BlobName != "" {
			st.kind = storeBlob
		}
	case storeEmbed, storeInline:
		st.kind = xrl.Type
		if ownBlob {
			warn("%s: <resource-list type=%q> also has blob- attributes: they are ignored", xmlWhere(xmlFile), xrl.Type)
		}
	case storeBlob:
		st.kind = storeBlob
		if st.blobName == "" {
			st.kind = storeEmbed
			warn("%s: <resource-list type=\"blob\"> has no blob-name: its items are embedded", xmlWhere(xmlFile))
		}
	default:
		return st, fmt.Errorf("%s: unknown resource-list type %q (valid: embed, blob, inline)", xmlWhere(xmlFile), xrl.Type)
	}

	if xrl.GoName != "" {
		if err := checkGoName(xrl.GoName); err != nil {
			return st, fmt.Errorf("%s: %w", xmlWhere(xmlFile), err)
		}
		if st.kind != storeInline {
			warn("%s: <resource-list goname=%q> is not type=\"inline\": goname is ignored", xmlWhere(xmlFile), xrl.GoName)
		}
	}
	return st, nil
}

// apply marks an item with where it is stored. The item's own goname overrides
// the one its resource-list cascades; its inline attribute forces the form its
// literal is written in.
func (st storage) apply(it *Item, xi *xmlItem, xmlFile string, warn warnFunc) error {
	itemGoName := xi.GoName
	switch xi.Inline {
	case "", formText, formBytes:
	default:
		return fmt.Errorf("%s: item %q: unknown inline %q (valid: text, bytes)", xmlWhere(xmlFile), it.File, xi.Inline)
	}
	if itemGoName != "" {
		if err := checkGoName(itemGoName); err != nil {
			return fmt.Errorf("%s: item %q: %w", xmlWhere(xmlFile), it.File, err)
		}
	}
	switch st.kind {
	case storeBlob:
		it.BlobName = st.blobName
		it.PreserveBlobID = st.preserveBlobID
		it.BlobAttach = st.blobAttach
	case storeInline:
		it.Inline = true
		it.GoName = cascadeMux(st.goName, itemGoName)
		it.InlineAs = xi.Inline
	}
	if itemGoName != "" && st.kind != storeInline {
		warn("%s: item %q has goname=%q outside a type=\"inline\" resource-list: goname is ignored", xmlWhere(xmlFile), it.File, itemGoName)
	}
	if xi.Inline != "" && st.kind != storeInline {
		warn("%s: item %q has inline=%q outside a type=\"inline\" resource-list: inline is ignored", xmlWhere(xmlFile), it.File, xi.Inline)
	}
	return nil
}

// checkGoName accepts the name of a Go source file the toolchain will compile:
// a bare file name ending in .go, not a test file and not one Go skips.
func checkGoName(name string) error {
	switch {
	case strings.ContainsAny(name, `/\`):
		return fmt.Errorf("goname %q: a file name is expected, not a path (the folder is the one of the bucket's dst)", name)
	case !strings.HasSuffix(name, ".go") || name == ".go":
		return fmt.Errorf("goname %q: the name must end in .go", name)
	case strings.HasSuffix(name, "_test.go"):
		return fmt.Errorf("goname %q: a _test.go file is not part of the package", name)
	case strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_"):
		return fmt.Errorf("goname %q: Go skips files whose name starts with . or _", name)
	}
	return nil
}

// How an inline item is written: the inline attribute of an item, and what its
// type resolves to when the attribute is absent.
const (
	formAuto  = ""      // decided by the bytes
	formText  = "text"  // a string literal: raw between backticks, else quoted
	formBytes = "bytes" // a byte slice literal in hex
)

// inlineForm says how an inline item is written: as its inline attribute
// forces it, else as the type it is served with says.
func inlineForm(it Item) string {
	if it.InlineAs != "" {
		return it.InlineAs
	}
	return mimeForm(itemMime(it))
}

// mimeForm maps a Content-Type to the form its content reads best in. Types
// that say nothing about the content (application/octet-stream, anything
// unknown) are left to the bytes.
func mimeForm(mime string) string {
	base, _, _ := strings.Cut(mime, ";")
	base = strings.ToLower(strings.TrimSpace(base))
	switch {
	case strings.HasPrefix(base, "text/"),
		strings.HasSuffix(base, "+json"), strings.HasSuffix(base, "+xml"), // image/svg+xml too
		base == "application/javascript", base == "application/json", base == "application/xml":
		return formText
	case strings.HasPrefix(base, "image/"), strings.HasPrefix(base, "font/"),
		strings.HasPrefix(base, "audio/"), strings.HasPrefix(base, "video/"),
		base == "application/pdf", base == "application/wasm", base == "application/zip",
		base == "application/vnd.ms-fontobject":
		return formBytes
	}
	return formAuto
}

// goBytesLiteral returns a Go expression of type []byte whose value is exactly
// data, written in the form given. The compiler lays every form out as static
// data, the same as a //go:embed variable: there is nothing to decode when the
// program starts.
//
// formText is written as it reads: a raw string between backticks where the
// bytes allow it, a quoted string per line where they do not (a carriage
// return would be dropped from a raw string, other control characters would be
// invisible in it, and bytes that are not UTF-8 need an escape). formBytes is
// written in hex. formAuto takes UTF-8 text as text and the rest as bytes.
func goBytesLiteral(data []byte, form string) string {
	if len(data) == 0 {
		return "[]byte{}"
	}
	if form == formAuto {
		form = formText
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			form = formBytes
		}
	}
	switch {
	case form == formBytes:
		return hexLiteral(data)
	case utf8.Valid(data) && rawStringSafe(data):
		return "[]byte(" + rawLiteral(string(data)) + ")"
	}
	return "[]byte(" + quotedLiteral(string(data)) + ")"
}

// rawStringSafe reports whether text keeps its bytes inside a raw string
// literal. Backticks do not count: rawLiteral splices them in.
func rawStringSafe(data []byte) bool {
	for _, r := range string(data) {
		switch {
		case r == '\t' || r == '\n':
		case r < 0x20 || r == 0x7f: // \r is dropped by the compiler; the rest cannot be seen
			return false
		case r == '\ufeff': // a byte order mark is not allowed inside a Go source file
			return false
		}
	}
	return true
}

// rawLiteral writes text between backticks. A raw string cannot hold a
// backtick, so each run of them is spliced in as a quoted string.
func rawLiteral(text string) string {
	var parts []string
	for text != "" {
		i := strings.IndexByte(text, '`')
		if i < 0 {
			parts = append(parts, "`"+text+"`")
			break
		}
		if i > 0 {
			parts = append(parts, "`"+text[:i]+"`")
		}
		n := i
		for n < len(text) && text[n] == '`' {
			n++
		}
		parts = append(parts, `"`+text[i:n]+`"`)
		text = text[n:]
	}
	return strings.Join(parts, " + ")
}

// quotedLiteral writes text as one quoted string per line, so the source reads
// line by line like the file it comes from.
func quotedLiteral(text string) string {
	var sb strings.Builder
	sb.WriteString(`""`)
	for text != "" {
		line := text
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			line = text[:i+1]
		}
		text = text[len(line):]
		sb.WriteString(" +\n\t")
		sb.WriteString(strconv.Quote(line))
	}
	return sb.String()
}

// hexLiteral writes data as a byte slice literal, 16 bytes per line.
func hexLiteral(data []byte) string {
	const hex = "0123456789abcdef"
	var sb strings.Builder
	sb.Grow(len(data)*6 + 16)
	sb.WriteString("[]byte{")
	for i, c := range data {
		if i%16 == 0 {
			sb.WriteString("\n\t")
		} else {
			sb.WriteByte(' ')
		}
		sb.WriteString("0x")
		sb.WriteByte(hex[c>>4])
		sb.WriteByte(hex[c&0x0f])
		sb.WriteByte(',')
	}
	sb.WriteString("\n}")
	return sb.String()
}

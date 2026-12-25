package goxml

import (
	"encoding/xml"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// smallXML has a few elements with attributes and text content.
const smallXML = `<?xml version="1.0" encoding="UTF-8"?>
<root xmlns:ns="http://example.com/ns">
  <item id="1" ns:type="a">Hello</item>
  <item id="2" ns:type="b">World</item>
  <item id="3">Text &amp; more</item>
</root>`

// genLargeXML builds an XML string with n child elements, each having
// attributes and text content, to exercise the parser on realistic input.
func genLargeXML(n int) string {
	var sb strings.Builder
	sb.WriteString(`<root xmlns:ns="http://example.com/ns">`)
	for i := 0; i < n; i++ {
		sb.WriteString(`<item id="`)
		sb.WriteString(strings.Repeat("x", 5))
		sb.WriteString(`" ns:type="val" class="cls">Some text content here</item>`)
	}
	sb.WriteString(`</root>`)
	return sb.String()
}

var (
	largeXML = genLargeXML(1000)
)

func TestParseLatin1(t *testing.T) {
	// ISO-8859-1 encoded XML: byte 0xFC = ü, 0xE4 = ä
	raw := []byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?>\n<root>Gr\xfc\xdfe und \xc4nderungen</root>")
	doc, err := Parse(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	root, _ := doc.Root()
	got := root.Stringvalue()
	want := "Grüße und Änderungen"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseLatin1Attributes(t *testing.T) {
	// Latin-1 bytes in attribute values: 0xE9 = é, 0xF6 = ö
	raw := []byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?>\n<root name=\"caf\xe9\" city=\"K\xf6ln\" />")
	doc, err := Parse(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	root, _ := doc.Root()
	attrs := root.Attributes()
	want := map[string]string{
		"name": "café",
		"city": "Köln",
	}
	for _, a := range attrs {
		if w, ok := want[a.Name]; ok {
			if a.Value != w {
				t.Errorf("attr %s: got %q, want %q", a.Name, a.Value, w)
			}
			delete(want, a.Name)
		}
	}
	if len(want) > 0 {
		t.Errorf("missing attributes: %v", want)
	}
}

// TestXMLPrefixAttribute checks that attributes in the xml namespace get
// the prefix xml, which is bound without a declaration.
func TestXMLPrefixAttribute(t *testing.T) {
	doc, err := Parse(strings.NewReader(`<root xml:lang="en"/>`))
	if err != nil {
		t.Fatal(err)
	}
	root, _ := doc.Root()
	attrs := root.Attributes()
	if len(attrs) != 1 {
		t.Fatalf("got %d attributes, want 1", len(attrs))
	}
	if a := attrs[0]; a.Prefix != "xml" || a.Name != "lang" {
		t.Errorf("got %s:%s, want xml:lang", a.Prefix, a.Name)
	}

	// A name that already carries the prefix is stored unchanged.
	elt := NewElement()
	elt.Name = "e"
	elt.SetAttribute(xml.Attr{Name: xml.Name{Space: "http://www.w3.org/XML/1998/namespace", Local: "xml:id"}, Value: "a"})
	if got, want := elt.ToXML(), `<e xml:id="a" />`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestParseLatin1HighBytes(t *testing.T) {
	// Test the full upper range (0x80–0xFF) survives the round-trip.
	// Build a Latin-1 text with bytes 0xA0..0xFF (printable upper half).
	var raw []byte
	raw = append(raw, []byte("<?xml version=\"1.0\" encoding=\"latin1\"?>\n<r>")...)
	for b := byte(0xA0); b != 0; b++ { // 0xA0..0xFF (wraps to 0)
		raw = append(raw, b)
	}
	raw = append(raw, []byte("</r>")...)

	doc, err := Parse(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	root, _ := doc.Root()
	got := root.Stringvalue()

	// Build the expected UTF-8 string from the same codepoints.
	var want strings.Builder
	for cp := rune(0xA0); cp <= 0xFF; cp++ {
		want.WriteRune(cp)
	}
	if got != want.String() {
		t.Errorf("high-byte round-trip failed:\n  got  %q\n  want %q", got, want.String())
	}
}

func TestParseLatin1RoundTrip(t *testing.T) {
	// Parse Latin-1, serialize to UTF-8 XML, re-parse, compare.
	raw := []byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?>\n<doc><p lang=\"fran\xe7ais\">\xc0 bient\xf4t!</p></doc>")
	doc, err := Parse(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	// Serialize to UTF-8 XML string.
	xmlStr := doc.ToXML()

	// The output should contain the correct UTF-8 characters.
	if !strings.Contains(xmlStr, "français") {
		t.Errorf("expected 'français' in XML output, got: %s", xmlStr)
	}
	if !strings.Contains(xmlStr, "À bientôt!") {
		t.Errorf("expected 'À bientôt!' in XML output, got: %s", xmlStr)
	}

	// Re-parse the UTF-8 output.
	doc2, err := Parse(strings.NewReader(xmlStr))
	if err != nil {
		t.Fatalf("re-parse failed: %v", err)
	}
	root2, _ := doc2.Root()
	if got := root2.Stringvalue(); got != "À bientôt!" {
		t.Errorf("round-trip text: got %q, want %q", got, "À bientôt!")
	}
}

func TestEscapeText(t *testing.T) {
	// In character data, " and ' must not be escaped (issue #3); & and <
	// must be, > only within the sequence ]]>.
	testdata := []struct {
		input string
		want  string
	}{
		{`<data><name>AO "Banana"</name></data>`, `<data><name>AO "Banana"</name></data>`},
		{`<data>it's 1 &lt; 2 &amp; 3 &gt; 2</data>`, `<data>it's 1 &lt; 2 &amp; 3 > 2</data>`},
		{`<data>a ]]&gt; b</data>`, `<data>a ]]&gt; b</data>`},
		{`<data>a ] ]> b</data>`, `<data>a ] ]> b</data>`},
	}
	for _, td := range testdata {
		doc, err := Parse(strings.NewReader(td.input))
		if err != nil {
			t.Fatal(err)
		}
		root, err := doc.Root()
		if err != nil {
			t.Fatal(err)
		}
		if got := root.ToXML(); got != td.want {
			t.Errorf("ToXML(%s): got %s, want %s", td.input, got, td.want)
		}
	}
}

func TestEscapeAttribute(t *testing.T) {
	// Attribute values are delimited by double quotes, so " must be escaped
	// in addition to & and <.
	input := `<data name="AO &quot;Banana&quot; &amp; Co &lt;3" other="it's fine" />`
	doc, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	root, err := doc.Root()
	if err != nil {
		t.Fatal(err)
	}
	want := `<data name="AO &quot;Banana&quot; &amp; Co &lt;3" other="it's fine" />`
	if got := root.ToXML(); got != want {
		t.Errorf("ToXML: got %s, want %s", got, want)
	}
}

// namespaceTests are documents with their serialization.
var namespaceTests = []struct {
	name, input, want string
}{
	{"same URI, prefix and default", `<out><w:foo xmlns:w="u"><yyy xmlns="u"/></w:foo></out>`, `<out><w:foo xmlns:w="u"><yyy xmlns="u" /></w:foo></out>`},
	{"two prefixes on one element", `<r xmlns="u" xmlns:p="u"><a p:x="1"/></r>`, `<r xmlns="u" xmlns:p="u"><a p:x="1" /></r>`},
	{"attribute prefix", `<r xmlns:p="u"><a p:x="1"/></r>`, `<r xmlns:p="u"><a p:x="1" /></r>`},
	{"prefix bound again", `<r xmlns:p="u"><a xmlns:p="v"><p:b/></a><p:c/></r>`, `<r xmlns:p="u"><a xmlns:p="v"><p:b /></a><p:c /></r>`},
	{"siblings", `<r><p:a xmlns:p="u"/><p:b xmlns:p="u"/></r>`, `<r><p:a xmlns:p="u" /><p:b xmlns:p="u" /></r>`},
	{"default namespace removed", `<r xmlns="u"><a xmlns=""><b/></a><c/></r>`, `<r xmlns="u"><a xmlns=""><b /></a><c /></r>`},
	{"redundant declaration", `<r xmlns:p="u"><p:a xmlns:p="u"/></r>`, `<r xmlns:p="u"><p:a /></r>`},
	{"attributes differ in prefix only", `<r xmlns:p="u" xmlns:q="v" x="1" p:x="2" q:x="3"/>`, `<r xmlns:p="u" xmlns:q="v" x="1" p:x="2" q:x="3" />`},
	{"declaration after use", `<p:r p:x="1" xmlns:p="u"/>`, `<p:r xmlns:p="u" p:x="1" />`},
	{"xml prefix", `<r xml:lang="de"><a xml:space="preserve"/></r>`, `<r xml:lang="de"><a xml:space="preserve" /></r>`},
	{"URI with special characters", `<r xmlns="u?a=1&amp;b=&quot;2"/>`, `<r xmlns="u?a=1&amp;b=&quot;2" />`},
	{"local name xmlns", `<r xmlns:p="u" p:xmlns="1"/>`, `<r xmlns:p="u" p:xmlns="1" />`},
	{"undeclared prefix", `<r x="1" q:x="2"><p:a/></r>`, `<r x="1" q:x="2"><p:a /></r>`},
}

// parseString parses a document that must be free of errors.
func parseString(t *testing.T, input string) *XMLDocument {
	t.Helper()
	doc, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse(%s): %v", input, err)
	}
	return doc
}

// names lists the names of all elements and attributes below n with prefix and
// namespace URI.
func names(n XMLNode) string {
	var sb strings.Builder
	if elt, ok := n.(*Element); ok {
		fmt.Fprintf(&sb, "<%s|%s|%s", elt.Prefix, elt.Name, elt.Namespaces[elt.Prefix])
		for _, a := range elt.Attributes() {
			fmt.Fprintf(&sb, " @%s|%s|%s", a.Prefix, a.Name, a.Namespace)
		}
		sb.WriteString(">")
	}
	for _, child := range n.Children() {
		sb.WriteString(names(child))
	}
	return sb.String()
}

// The loops in the following tests reveal results that depend on the order of
// a map iteration.
const repeat = 100

func TestNamespaceSerialization(t *testing.T) {
	for _, tc := range namespaceTests {
		t.Run(tc.name, func(t *testing.T) {
			for range repeat {
				if got := parseString(t, tc.input).ToXML(); got != tc.want {
					t.Fatalf("ToXML(%s)\n got %s\nwant %s", tc.input, got, tc.want)
				}
			}
		})
	}
}

func TestNamespaceRoundTrip(t *testing.T) {
	for _, tc := range namespaceTests {
		t.Run(tc.name, func(t *testing.T) {
			for range repeat {
				doc := parseString(t, tc.input)
				again := parseString(t, doc.ToXML())
				if got, want := names(again), names(doc); got != want {
					t.Fatalf("round trip of %s\n got %s\nwant %s", tc.input, got, want)
				}
			}
		})
	}
}

func TestParsePrefixes(t *testing.T) {
	testdata := []struct{ input, want string }{
		{`<r xmlns="u" xmlns:p="u" xmlns:q="u"><p:a q:x="1" y="2"/><b/></r>`, `<|r|u><p|a|u @q|x|u @|y|><|b|u>`},
		{`<r xml:lang="de"/>`, `<|r| @xml|lang|http://www.w3.org/XML/1998/namespace>`},
		{`<p:r q:x="1"/>`, `<p|r| @q|x|q>`},
	}
	for _, tc := range testdata {
		for range repeat {
			if got := names(parseString(t, tc.input)); got != tc.want {
				t.Fatalf("names in %s\n got %s\nwant %s", tc.input, got, tc.want)
			}
		}
	}
}

func TestParseTagMismatch(t *testing.T) {
	testdata := []struct{ input, want string }{
		{`<a></b>`, `XML syntax error on line 1: element <a> closed by </b>`},
		{"<a>\n<b>\n</a>", `XML syntax error on line 3: element <b> closed by </a>`},
		{`<p:a></a>`, `XML syntax error on line 1: element <a> in space p closed by </a> in space ""`},
		{`<a xmlns:p="u" xmlns:q="u"><p:b></q:b></a>`, `XML syntax error on line 1: element <b> in space p closed by </b> in space q`},
		{`<a/></a>`, `XML syntax error on line 1: unexpected end element </a>`},
		{`<a>`, `XML syntax error on line 1: unexpected EOF`},
	}
	for _, tc := range testdata {
		_, err := Parse(strings.NewReader(tc.input))
		if err == nil {
			t.Errorf("Parse(%q): expected an error", tc.input)
			continue
		}
		var syntaxError *xml.SyntaxError
		if !errors.As(err, &syntaxError) || err.Error() != tc.want {
			t.Errorf("Parse(%q)\n got %v\nwant %s", tc.input, err, tc.want)
		}
	}
}

// TestNamespaceConstructed checks elements that were not created by Parse.
func TestNamespaceConstructed(t *testing.T) {
	newElement := func(prefix, name string, namespaces ...string) *Element {
		elt := NewElement()
		elt.Prefix, elt.Name = prefix, name
		for i := 0; i < len(namespaces); i += 2 {
			elt.Namespaces[namespaces[i]] = namespaces[i+1]
		}
		return elt
	}
	set := func(elt *Element, space, local, value string) {
		elt.SetAttribute(xml.Attr{Name: xml.Name{Space: space, Local: local}, Value: value})
	}
	testdata := []struct {
		name  string
		build func() *Element
		want  string
	}{
		{"inherited by the child", func() *Element {
			r := newElement("p", "r", "p", "u", "", "d")
			r.Append(newElement("p", "a"))
			r.Append(newElement("", "b"))
			return r
		}, `<p:r xmlns="d" xmlns:p="u"><p:a /><b /></p:r>`},
		{"no default namespace for attributes", func() *Element {
			r := newElement("", "r", "", "u")
			set(r, "u", "x", "1")
			return r
		}, `<r xmlns="u" xmlns:ns0="u" ns0:x="1" />`},
		{"first of several prefixes", func() *Element {
			r := newElement("", "r", "", "u", "q", "u", "p", "u")
			set(r, "u", "x", "1")
			return r
		}, `<r xmlns="u" xmlns:p="u" xmlns:q="u" p:x="1" />`},
		{"attribute prefix from the parent", func() *Element {
			r, a := newElement("", "r", "p", "u"), newElement("", "a")
			set(a, "u", "x", "1")
			r.Append(a)
			return r
		}, `<r xmlns:p="u"><a p:x="1" /></r>`},
		{"undeclared attribute prefix", func() *Element {
			r := newElement("", "r")
			set(r, "u", "p:x", "1")
			return r
		}, `<r xmlns:p="u" p:x="1" />`},
		{"conflicting prefixes", func() *Element {
			r := newElement("p", "r", "p", "u")
			set(r, "v", "p:x", "1")
			set(r, "w", "q:x", "2")
			set(r, "z", "q:x", "3")
			return r
		}, `<p:r xmlns:ns0="v" xmlns:ns1="z" xmlns:p="u" xmlns:q="w" ns0:x="1" q:x="2" ns1:x="3" />`},
		{"replaced attribute", func() *Element {
			r := newElement("", "r", "p", "u")
			set(r, "u", "x", "1")
			set(r, "u", "x", "2")
			set(r, "", "x", "3")
			set(r, "", "p:x", "4")
			return r
		}, `<r xmlns:p="u" x="3" p:x="4" />`},
		{"same local name without and with namespace", func() *Element {
			r := newElement("", "r")
			set(r, "u", "x", "1")
			set(r, "", "x", "2")
			return r
		}, `<r xmlns:ns0="u" ns0:x="1" x="2" />`},
		{"appended attributes", func() *Element {
			r := newElement("", "r")
			r.Append(Attribute{Name: "x", Prefix: "p", Namespace: "u", Value: "1"})
			r.Append(&Attribute{Name: "y", Prefix: "p", Namespace: "u", Value: "2"})
			return r
		}, `<r xmlns:p="u" p:x="1" p:y="2" />`},
		{"declarations as attributes", func() *Element {
			r := newElement("p", "r", "p", "u")
			set(r, "", "xmlns:p", "u")
			set(r, "", "xmlns", "d")
			set(r, "xmlns", "q", "v")
			set(r, "v", "q:x", "1")
			return r
		}, `<p:r xmlns="d" xmlns:p="u" xmlns:q="v" q:x="1" />`},
	}
	for _, tc := range testdata {
		t.Run(tc.name, func(t *testing.T) {
			for range repeat {
				got := tc.build().ToXML()
				if got != tc.want {
					t.Fatalf("\n got %s\nwant %s", got, tc.want)
				}
				if again := parseString(t, got).ToXML(); again != got {
					t.Fatalf("round trip\n got %s\nwant %s", again, got)
				}
			}
		})
	}
}

// TestNamespacePartOfTree checks that elements serialized without their
// ancestors declare the namespaces they get from there.
func TestNamespacePartOfTree(t *testing.T) {
	const input = `<r xmlns:p="u"><p:a p:x="1"/><b xmlns="v"/>text</r>`
	const wantInner = `<p:a xmlns:p="u" p:x="1" /><b xmlns="v" xmlns:p="u" />text`
	for range repeat {
		root, err := parseString(t, input).Root()
		if err != nil {
			t.Fatal(err)
		}
		if got := root.InnerXML(); got != wantInner {
			t.Fatalf("InnerXML\n got %s\nwant %s", got, wantInner)
		}
	}

	// The child has no namespace declarations of its own.
	parent, child := NewElement(), NewElement()
	parent.Name, child.Name = "r", "a"
	parent.Namespaces["p"] = "u"
	child.Prefix = "p"
	parent.Append(child)
	const want = `<p:a xmlns:p="u" />`
	if got := child.ToXML(); got != want {
		t.Errorf("ToXML: got %s, want %s", got, want)
	}
	if got := parent.InnerXML(); got != want {
		t.Errorf("InnerXML: got %s, want %s", got, want)
	}
}

// writeWithStartTag is a serializer outside of goxml that writes elements with
// StartTag.
func writeWithStartTag(sb *strings.Builder, n XMLNode, scope NamespaceScope) {
	elt, ok := n.(*Element)
	if !ok {
		for _, child := range n.Children() {
			writeWithStartTag(sb, child, scope)
		}
		if cd, ok := n.(CharData); ok {
			sb.WriteString(EscapeText(cd.Contents))
		}
		return
	}
	tag, inner := elt.StartTag(scope)
	sb.WriteString("<" + tag.Name)
	for _, att := range append(tag.Namespaces, tag.Attributes...) {
		sb.WriteString(" " + att.Name.Local + `="` + EscapeAttr(att.Value) + `"`)
	}
	if len(elt.Children()) == 0 {
		sb.WriteString(" />")
		return
	}
	sb.WriteString(">")
	for _, child := range elt.Children() {
		writeWithStartTag(sb, child, inner)
	}
	sb.WriteString("</" + tag.Name + ">")
}

func TestStartTag(t *testing.T) {
	for _, tc := range namespaceTests {
		t.Run(tc.name, func(t *testing.T) {
			for range repeat {
				var sb strings.Builder
				writeWithStartTag(&sb, parseString(t, tc.input), NewNamespaceScope(nil))
				if got := sb.String(); got != tc.want {
					t.Fatalf("StartTag(%s)\n got %s\nwant %s", tc.input, got, tc.want)
				}
			}
		})
	}

	// A part of a tree declares the bindings of the ancestors it needs.
	root, err := parseString(t, `<r xmlns:p="u"><p:a p:x="1"/></r>`).Root()
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	writeWithStartTag(&sb, root.Children()[0], NewNamespaceScope(root))
	if got, want := sb.String(), `<p:a xmlns:p="u" p:x="1" />`; got != want {
		t.Errorf("part of a tree: got %s, want %s", got, want)
	}
}

func isBlankText(n XMLNode) bool {
	cd, ok := n.(CharData)
	return ok && strings.Trim(cd.Contents, " \t\r\n") == ""
}

func isComment(n XMLNode) bool {
	_, ok := n.(Comment)
	return ok
}

func TestRemoveChildren(t *testing.T) {
	never := func(XMLNode) bool { return false }
	always := func(XMLNode) bool { return true }
	testdata := []struct {
		name    string
		input   string
		remove  func(XMLNode) bool
		removed int
		want    string
	}{
		{"whitespace", "<r>\n  <a>1</a>\n  <b> </b>\n</r>", isBlankText, 3, "<r><a>1</a><b> </b></r>"},
		{"merge text", "<r>x<!--c-->y</r>", isComment, 1, "<r>xy</r>"},
		{"merge several", "<r><!--c-->x<!--c--><!--c-->y<!--c-->z<a />w<!--c--></r>", isComment, 5, "<r>xyz<a />w</r>"},
		{"nothing", "<r>x<a />y</r>", never, 0, "<r>x<a />y</r>"},
		{"all", "<r>x<a />y</r>", always, 3, "<r />"},
		{"no children", "<r/>", always, 0, "<r />"},
	}
	for _, tc := range testdata {
		t.Run(tc.name, func(t *testing.T) {
			doc := parseString(t, tc.input)
			root, err := doc.Root()
			if err != nil {
				t.Fatal(err)
			}
			if got := root.RemoveChildren(tc.remove); got != tc.removed {
				t.Errorf("removed %d children, want %d", got, tc.removed)
			}
			if got := doc.ToXML(); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRemoveChildrenKeepsIDs(t *testing.T) {
	root, err := parseString(t, "<r> <a/> x<!--c-->y <b/> </r>").Root()
	if err != nil {
		t.Fatal(err)
	}
	before := slices.Clone(root.Children()) // " ", a, " x", comment, "y ", b, " "
	removed := root.RemoveChildren(func(n XMLNode) bool { return isBlankText(n) || isComment(n) })
	if removed != 3 {
		t.Errorf("removed %d children, want 3", removed)
	}
	var got []int
	for _, n := range root.Children() {
		got = append(got, n.GetID())
	}
	want := []int{before[1].GetID(), before[2].GetID(), before[5].GetID()}
	if !slices.Equal(got, want) {
		t.Errorf("got IDs %v, want %v", got, want)
	}
}

func TestRemoveChildrenParent(t *testing.T) {
	root, err := parseString(t, "<r><a/><b/><c/></r>").Root()
	if err != nil {
		t.Fatal(err)
	}
	children := slices.Clone(root.Children())
	a, b, c := children[0].(*Element), children[1].(*Element), children[2].(*Element)
	other := NewElement()
	other.Append(b) // moved, but still a child of root
	root.RemoveChildren(func(n XMLNode) bool { return n != XMLNode(c) })
	if a.Parent != nil {
		t.Errorf("parent of the removed element is %v, want nil", a.Parent)
	}
	if b.Parent != XMLNode(other) {
		t.Error("the element moved to another parent lost it")
	}
	if c.Parent != XMLNode(root) {
		t.Error("the remaining element lost its parent")
	}
}

func BenchmarkParse_Small(b *testing.B) {
	data := smallXML
	b.ResetTimer()
	for b.Loop() {
		_, _ = Parse(strings.NewReader(data))
	}
}

func BenchmarkParse_Large(b *testing.B) {
	data := largeXML
	b.ResetTimer()
	for b.Loop() {
		_, _ = Parse(strings.NewReader(data))
	}
}

func BenchmarkToXML_Small(b *testing.B) {
	doc, _ := Parse(strings.NewReader(smallXML))
	b.ResetTimer()
	for b.Loop() {
		_ = doc.ToXML()
	}
}

func BenchmarkToXML_Large(b *testing.B) {
	doc, _ := Parse(strings.NewReader(largeXML))
	b.ResetTimer()
	for b.Loop() {
		_ = doc.ToXML()
	}
}

func BenchmarkStringvalue_Small(b *testing.B) {
	doc, _ := Parse(strings.NewReader(smallXML))
	root, _ := doc.Root()
	b.ResetTimer()
	for b.Loop() {
		_ = root.Stringvalue()
	}
}

func BenchmarkStringvalue_Large(b *testing.B) {
	doc, _ := Parse(strings.NewReader(largeXML))
	root, _ := doc.Root()
	b.ResetTimer()
	for b.Loop() {
		_ = root.Stringvalue()
	}
}

func BenchmarkAttributes(b *testing.B) {
	doc, _ := Parse(strings.NewReader(largeXML))
	root, _ := doc.Root()
	items := root.Children()
	b.ResetTimer()
	for b.Loop() {
		for _, child := range items {
			if elt, ok := child.(*Element); ok {
				_ = elt.Attributes()
			}
		}
	}
}

// TestAttributeDocumentOrder checks that the attributes of an element come
// after the element and before its children in document order.
func TestAttributeDocumentOrder(t *testing.T) {
	doc, err := Parse(strings.NewReader(`<r a="1" b="2"><c d="3"/>text</r>`))
	if err != nil {
		t.Fatal(err)
	}
	r, _ := doc.Root()
	c := r.Children()[0].(*Element)
	text := r.Children()[1]
	// Ask for the attributes of the child first, as an XPath step would.
	nodes := SortByDocumentOrder{text, c.Attributes()[0], c, r.Attributes()[1], r.Attributes()[0], r}
	nodes = nodes.SortAndEliminateDuplicates()
	var got []string
	for _, n := range nodes {
		switch t := n.(type) {
		case *Element:
			got = append(got, t.Name)
		case *Attribute:
			got = append(got, "@"+t.Name)
		default:
			got = append(got, "text")
		}
	}
	if want := []string{"r", "@a", "@b", "c", "@d", "text"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestAttributeIDsStable checks that changing the attributes of an element
// keeps the IDs of the attributes that stay.
func TestAttributeIDsStable(t *testing.T) {
	doc, err := Parse(strings.NewReader(`<r a="1" b="2"/>`))
	if err != nil {
		t.Fatal(err)
	}
	r, _ := doc.Root()
	idA, idB := r.Attributes()[0].ID, r.Attributes()[1].ID
	r.SetAttribute(xml.Attr{Name: xml.Name{Local: "c"}, Value: "3"})
	r.Append(Attribute{Name: "b", Value: "changed"})
	r.Append(Attribute{Name: "d", Value: "4"})
	attrs := r.Attributes()
	if len(attrs) != 4 {
		t.Fatalf("got %d attributes, want 4", len(attrs))
	}
	if attrs[0].ID != idA || attrs[1].ID != idB {
		t.Errorf("IDs changed from %d, %d to %d, %d", idA, idB, attrs[0].ID, attrs[1].ID)
	}
	if attrs[1].Value != "changed" {
		t.Errorf("b = %q, want changed", attrs[1].Value)
	}
	if !(idB < attrs[2].ID && attrs[2].ID < attrs[3].ID) {
		t.Errorf("new attributes have IDs %d, %d, want increasing after %d", attrs[2].ID, attrs[3].ID, idB)
	}
}

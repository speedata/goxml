package goxml

import (
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
)

// xmlNamespace is bound to the prefix xml by definition, without a declaration.
const xmlNamespace = "http://www.w3.org/XML/1998/namespace"

var (
	// Attribute values are delimited by double quotes, so " must be escaped in
	// addition to & and <.
	attrEntitiesReplacer = strings.NewReplacer("&", "&amp;", "<", "&lt;", "\"", "&quot;")
	// In character data only & and < must be escaped; > only within the
	// sequence ]]>.
	textEntitiesReplacer = strings.NewReplacer("&", "&amp;", "<", "&lt;", "]]>", "]]&gt;")
	nextID               atomic.Int64
)

// charsetReader returns a reader that converts the named charset to UTF-8.
// Supports ISO-8859-1 (Latin-1) and US-ASCII without external dependencies.
func charsetReader(charset string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(charset) {
	case "iso-8859-1", "latin-1", "latin1":
		return newLatin1Reader(input), nil
	case "us-ascii", "ascii":
		return input, nil
	case "utf-8":
		return input, nil
	default:
		return nil, fmt.Errorf("unsupported charset: %s", charset)
	}
}

// latin1Reader converts ISO-8859-1 encoded bytes to UTF-8.
type latin1Reader struct {
	r   io.Reader
	buf [1024]byte
}

func newLatin1Reader(r io.Reader) *latin1Reader {
	return &latin1Reader{r: r}
}

func (l *latin1Reader) Read(p []byte) (int, error) {
	// Read raw bytes, then expand each byte >= 0x80 to its 2-byte UTF-8 form.
	// We read at most half of len(p) raw bytes to guarantee enough room.
	max := len(p) / 2
	if max == 0 {
		max = 1
	}
	if max > len(l.buf) {
		max = len(l.buf)
	}
	n, err := l.r.Read(l.buf[:max])
	j := 0
	for i := 0; i < n; i++ {
		b := l.buf[i]
		if b < 0x80 {
			p[j] = b
			j++
		} else {
			p[j] = 0xC0 | (b >> 6)
			p[j+1] = 0x80 | (b & 0x3F)
			j += 2
		}
	}
	return j, err
}

func newID() int {
	return int(nextID.Add(1))
}

// NewID returns a unique node ID. Use this when constructing XML nodes
// programmatically outside of the parser.
func NewID() int {
	return newID()
}

// XMLNode is one of Document, Element, CharData, ProcInst, Comment, NamespaceNode
type XMLNode interface {
	toxml(nsScope) string
	setParent(XMLNode)
	getID() int
	// GetID returns a unique integer identifier for this node.
	GetID() int
	Children() []XMLNode
}

// SortAndEliminateDuplicates returns the nodes sorted in document order and
// duplicates deleted.
func (xn SortByDocumentOrder) SortAndEliminateDuplicates() SortByDocumentOrder {
	sort.Sort(xn)
	if len(xn) < 2 {
		return xn
	}

	var e int = 1
	for i := 1; i < len(xn); i++ {
		if xn[i].getID() == xn[i-1].getID() {
			continue
		}
		xn[e] = xn[i]
		e++
	}

	return xn[:e]
}

// Appender implements the function Append(XMLNode)
type Appender interface {
	Append(n XMLNode)
}

// Attribute represents an attribute
type Attribute struct {
	ID        int
	Name      string
	Namespace string
	Prefix    string
	Value     string
	Parent    XMLNode
}

func (a Attribute) String() string {
	return fmt.Sprintf("%s=%q", a.Name, a.Value)
}

// Stringvalue returns the attribute value.
func (a Attribute) Stringvalue() string {
	return a.Value
}

// Children returns the empty sequence.
func (a Attribute) Children() []XMLNode {
	return nil
}

func (a Attribute) setParent(n XMLNode) {
	// no-op: Parent is set via Attributes() cache
}

// getID returns the ID of this node
func (a Attribute) getID() int {
	return a.ID
}

// GetID returns the ID of this node.
func (a Attribute) GetID() int {
	return a.ID
}

// toxml returns the XML representation of the attribute.
func (a Attribute) toxml(scope nsScope) string {
	name := a.Name
	if a.Prefix != "" && !strings.Contains(name, ":") {
		name = a.Prefix + ":" + name
	}
	return name + "=\"" + EscapeAttr(a.Value) + "\""
}

// attribute is an attribute as stored in an element. The prefix is either in
// the field prefix (parsed attributes) or part of Name.Local (attributes set
// with SetAttribute); use split to get at it.
type attribute struct {
	xml.Attr
	prefix string
	id     int // ID of the Attribute that Element.Attributes returns
}

// split returns the prefix and the local part of the attribute name.
func (a attribute) split() (prefix, local string) {
	if a.prefix != "" {
		return a.prefix, a.Name.Local
	}
	if before, after, ok := strings.Cut(a.Name.Local, ":"); ok && before != "" && after != "" {
		return before, after
	}
	return "", a.Name.Local
}

// declaration reports whether a is a namespace declaration and returns the
// declared prefix. The parser never stores these as attributes, but they can be
// set with SetAttribute.
func (a attribute) declaration() (prefix string, ok bool) {
	if a.Name.Space == "xmlns" {
		return a.Name.Local, true
	}
	if a.Name.Space != "" {
		return "", false
	}
	if a.Name.Local == "xmlns" {
		return "", true
	}
	return strings.CutPrefix(a.Name.Local, "xmlns:")
}

// Element represents an XML element
type Element struct {
	ID         int
	Name       string
	Prefix     string
	Parent     XMLNode
	Namespaces map[string]string
	children   []XMLNode
	attributes []attribute
	attrCache  []*Attribute // cached Attribute objects with stable IDs
	Line       int
	Pos        int
}

// NewElement returns an initialized Element.
func NewElement() *Element {
	elt := Element{}
	elt.Namespaces = make(map[string]string)
	return &elt
}

func (elt Element) String() string {
	return elt.Stringvalue()
}

// Stringvalue returns the text nodes of this elements and its children.
func (elt *Element) Stringvalue() string {
	var sb strings.Builder
	elt.appendStringvalue(&sb)
	return sb.String()
}

func (elt *Element) appendStringvalue(sb *strings.Builder) {
	for _, cld := range elt.children {
		switch t := cld.(type) {
		case CharData:
			sb.WriteString(t.Contents)
		case *Element:
			t.appendStringvalue(sb)
		}
	}
}

// Append appends an XML node to the element.
func (elt *Element) Append(n XMLNode) {
	switch t := n.(type) {
	case Attribute:
		elt.appendAttribute(&t)
		return
	case *Attribute:
		elt.appendAttribute(t)
		return
	case CharData:
		// combine string cdata string if necessary
		if l := len(elt.children); l > 0 {
			if str, ok := elt.children[l-1].(CharData); ok {
				elt.children[l-1] = CharData{Contents: str.Contents + t.Contents}
				return
			}
		}
	case *CharData:
		// combine string cdata string if necessary
		if l := len(elt.children); l > 0 {
			if str, ok := elt.children[l-1].(*CharData); ok {
				elt.children[l-1] = CharData{Contents: str.Contents + t.Contents}
				return
			}
		}
	default:
		// do nothing
	}
	elt.children = append(elt.children, n)
	n.setParent(elt)
}

// Children returns all child nodes from elt
func (elt *Element) Children() []XMLNode {
	return elt.children
}

// RemoveChildren removes the children of elt for which remove returns true
// and returns how many it removed. remove is called once for each child, in
// order, and must not change elt. The remaining children keep their order and
// IDs. Text nodes that become adjacent are merged into one, which has the ID
// of the first.
//
// The children are removed in place, so a slice returned by Children before is
// no longer valid. If nothing is removed, elt is not written to.
func (elt *Element) RemoveChildren(remove func(XMLNode) bool) int {
	first := slices.IndexFunc(elt.children, remove)
	if first < 0 {
		return 0
	}
	removed := 0
	kept := elt.children[:first]
	for i, child := range elt.children[first:] {
		// remove has already been called for the first one.
		if i == 0 || remove(child) {
			removed++
			// The node may have been appended to another element since.
			if c, ok := child.(*Element); ok && c.Parent == XMLNode(elt) {
				c.Parent = nil
			}
			continue
		}
		if l := len(kept); l > 0 {
			if prev, ok := textNode(kept[l-1]); ok {
				if cur, ok := textNode(child); ok {
					kept[l-1] = CharData{ID: prev.ID, Contents: prev.Contents + cur.Contents}
					continue
				}
			}
		}
		kept = append(kept, child)
	}
	clear(elt.children[len(kept):]) // let the garbage collector free the nodes
	elt.children = kept
	return removed
}

// textNode returns n as CharData if it is a text node.
func textNode(n XMLNode) (CharData, bool) {
	switch t := n.(type) {
	case CharData:
		return t, true
	case *CharData:
		return *t, true
	}
	return CharData{}, false
}

// appendAttribute adds a to the attributes of elt or changes the value of the
// attribute with the same name.
func (elt *Element) appendAttribute(a *Attribute) {
	attr := attribute{Attr: xml.Attr{
		Name:  xml.Name{Local: a.Name, Space: a.Namespace},
		Value: a.Value,
	}}
	if a.Namespace != "" && !strings.Contains(a.Name, ":") {
		attr.prefix = a.Prefix
	}
	elt.attrCache = nil // invalidate cache
	for i, cur := range elt.attributes {
		if elt.sameName(cur, attr) {
			elt.attributes[i].Value = a.Value
			return
		}
	}
	attr.id = newID()
	elt.attributes = append(elt.attributes, attr)
}

// sameName reports whether a and b have the same expanded name. A name that
// carries a prefix but no namespace is resolved with the namespaces of elt.
func (elt *Element) sameName(a, b attribute) bool {
	aPrefix, aLocal := a.split()
	bPrefix, bLocal := b.split()
	if aLocal != bLocal {
		return false
	}
	aSpace, bSpace := a.Name.Space, b.Name.Space
	if aPrefix != "" && aPrefix == bPrefix && (aSpace == "" || bSpace == "") {
		return true
	}
	if aSpace == "" && aPrefix != "" {
		aSpace = elt.Namespaces[aPrefix]
	}
	if bSpace == "" && bPrefix != "" {
		bSpace = elt.Namespaces[bPrefix]
	}
	if aSpace == "" && bSpace == "" {
		return aPrefix == bPrefix
	}
	return aSpace == bSpace
}

// attributePrefix returns the prefix for an attribute in the namespace uri:
// of all prefixes bound to uri the first in alphabetical order, or "" if there
// is none. The default namespace does not apply to attributes.
func attributePrefix(namespaces map[string]string, uri string) string {
	if uri == "" {
		return ""
	}
	if uri == xmlNamespace {
		return "xml"
	}
	found := ""
	for prefix, ns := range namespaces {
		if ns == uri && prefix != "" && (found == "" || prefix < found) {
			found = prefix
		}
	}
	return found
}

// SetAttribute appends attr to the list of attributes of elt. If an attribute
// of this name already exists, the existing one will be discarded.
func (elt *Element) SetAttribute(attr xml.Attr) {
	var newAttributes = make([]attribute, 0, len(elt.attributes)+1)
	// add all attributes except the one to be replaced
	for _, curattr := range elt.attributes {
		if !elt.sameName(curattr, attribute{Attr: attr}) {
			newAttributes = append(newAttributes, curattr)
		}
	}
	// add the new attribute, unless its name already carries a prefix
	if !strings.Contains(attr.Name.Local, ":") {
		if prefix := attributePrefix(elt.Namespaces, attr.Name.Space); prefix != "" {
			attr.Name.Local = prefix + ":" + attr.Name.Local
		}
	}
	newAttributes = append(newAttributes, attribute{Attr: attr, id: newID()})
	elt.attributes = newAttributes
	elt.attrCache = nil // invalidate cache
}

// Attributes returns all attributes for this element. An attribute keeps its ID
// as long as it belongs to the element. The parser gives the attributes IDs
// between the ID of the element and those of its children, so that the IDs
// follow the document order.
func (elt *Element) Attributes() []*Attribute {
	if elt.attrCache != nil {
		return elt.attrCache
	}
	var attribs []*Attribute
	for i, xmlattr := range elt.attributes {
		if xmlattr.id == 0 {
			xmlattr.id = newID()
			elt.attributes[i].id = xmlattr.id
		}
		attr := &Attribute{
			ID:        xmlattr.id,
			Name:      xmlattr.Name.Local,
			Value:     xmlattr.Value,
			Namespace: xmlattr.Name.Space,
			Prefix:    xmlattr.prefix,
			Parent:    elt,
		}
		// SetAttribute stores the prefix in the name.
		if attr.Prefix == "" && !strings.Contains(attr.Name, ":") {
			attr.Prefix = attributePrefix(elt.Namespaces, attr.Namespace)
		}
		attribs = append(attribs, attr)
	}
	elt.attrCache = attribs
	return attribs
}

func (elt *Element) setParent(n XMLNode) {
	elt.Parent = n
}

// getID returns the ID of this node
func (elt *Element) getID() int {
	return elt.ID
}

// GetID returns the ID of this node.
func (elt *Element) GetID() int {
	return elt.ID
}

// nsScope holds the namespace bindings at one point of the serialization.
type nsScope struct {
	// declared has the bindings that are in effect in the output, prefix to
	// URI. It is shared between siblings and must not be changed.
	declared map[string]string
	// outer has the bindings of the ancestors that are not part of the output,
	// when only a part of a tree is serialized.
	outer map[string]string
}

// newScope returns the scope for serializing a part of a tree without its
// ancestors, which are parent and the elements above it.
func newScope(parent XMLNode) nsScope {
	outer := make(map[string]string)
	for elt, ok := parent.(*Element); ok && elt != nil; elt, ok = elt.Parent.(*Element) {
		for prefix, uri := range elt.Namespaces {
			if _, exists := outer[prefix]; !exists {
				outer[prefix] = uri
			}
		}
	}
	return nsScope{
		declared: map[string]string{"xml": xmlNamespace},
		outer:    outer,
	}
}

// ToXML returns a valid XML document
func (elt *Element) ToXML() string {
	return elt.toxml(newScope(elt.Parent))
}

// InnerXML returns the XML representation of the children of this element.
// Each child declares all the namespaces it needs.
func (elt *Element) InnerXML() string {
	var sb strings.Builder
	scope := newScope(elt)
	for _, child := range elt.children {
		sb.WriteString(child.toxml(scope))
	}
	return sb.String()
}

// startTag collects the namespace declarations of a start tag.
type startTag struct {
	elt      *Element
	scope    nsScope           // the scope inside of the element
	added    map[string]string // declarations to write, nil if there are none
	prefixes []string          // prefixes used by the names in the tag
}

// declare binds prefix to uri, unless this binding is already in effect.
func (st *startTag) declare(prefix, uri string) {
	if st.scope.declared[prefix] == uri {
		return
	}
	if st.added == nil {
		st.added = make(map[string]string)
		st.scope.declared = maps.Clone(st.scope.declared)
	}
	st.added[prefix] = uri
	st.scope.declared[prefix] = uri
}

// inherit declares prefix if its binding comes from an ancestor that is not
// part of the output.
func (st *startTag) inherit(prefix string) {
	if _, ok := st.scope.declared[prefix]; ok {
		return
	}
	if uri, ok := st.scope.outer[prefix]; ok {
		st.declare(prefix, uri)
	}
}

// attributeName returns the name to write for att and declares its prefix if
// necessary.
func (st *startTag) attributeName(att attribute) string {
	prefix, local := att.split()
	uri := att.Name.Space
	switch {
	case uri == xmlNamespace:
		return "xml:" + local
	case uri == "" && prefix == "":
		return local
	case uri == "":
		// Only the prefix is known, its binding has to come from the context.
		st.inherit(prefix)
	default:
		prefix = st.bind(prefix, uri)
	}
	st.prefixes = append(st.prefixes, prefix)
	return prefix + ":" + local
}

// bind makes sure that an attribute prefix is bound to uri and returns this
// prefix. It is the given one, unless that is empty or has another meaning in
// the same start tag.
func (st *startTag) bind(prefix, uri string) string {
	if prefix != "" {
		cur, bound := st.scope.declared[prefix]
		if cur == uri {
			return prefix
		}
		if !bound && prefix == uri {
			// The parser reports an undeclared prefix as the namespace. Such
			// a name is written as it was read.
			return prefix
		}
		_, own := st.elt.Namespaces[prefix]
		_, added := st.added[prefix]
		if !own && !added && prefix != "xml" && prefix != "xmlns" && !slices.Contains(st.prefixes, prefix) {
			st.declare(prefix, uri)
			return prefix
		}
	}
	if prefix = attributePrefix(st.scope.declared, uri); prefix != "" {
		return prefix
	}
	if prefix = attributePrefix(st.scope.outer, uri); prefix != "" {
		if _, bound := st.scope.declared[prefix]; !bound && !slices.Contains(st.prefixes, prefix) {
			st.declare(prefix, uri)
			return prefix
		}
	}
	for i := 0; ; i++ {
		prefix = fmt.Sprintf("ns%d", i)
		if _, bound := st.scope.outer[prefix]; bound {
			continue
		}
		if _, bound := st.scope.declared[prefix]; !bound && !slices.Contains(st.prefixes, prefix) {
			st.declare(prefix, uri)
			return prefix
		}
	}
}

func (elt *Element) toxml(scope nsScope) string {
	tag, inner := elt.startTag(scope)
	var sb strings.Builder
	sb.WriteByte('<')
	sb.WriteString(tag.Name)
	for _, list := range [][]xml.Attr{tag.Namespaces, tag.Attributes} {
		for _, att := range list {
			sb.WriteByte(' ')
			sb.WriteString(att.Name.Local)
			sb.WriteString("=\"")
			sb.WriteString(EscapeAttr(att.Value))
			sb.WriteByte('"')
		}
	}
	if len(elt.children) == 0 {
		sb.WriteString(" />")
		return sb.String()
	}
	sb.WriteString(">")
	for _, child := range elt.children {
		sb.WriteString(child.toxml(inner))
	}
	sb.WriteString("</")
	sb.WriteString(tag.Name)
	sb.WriteByte('>')
	return sb.String()
}

// NamespaceScope holds the namespace bindings that are in effect at one point
// of a serialization. Use it with Element.StartTag to write XML with an own
// serializer. A NamespaceScope is not changed by StartTag and may be used for
// any number of siblings.
type NamespaceScope struct {
	scope nsScope
}

// NewNamespaceScope returns the scope for serializing nodes whose parent is
// parent, without writing parent and its ancestors. Bindings of these
// ancestors are declared where the output needs them. parent may be nil or a
// document, then no bindings are in effect except the one of the prefix xml.
func NewNamespaceScope(parent XMLNode) NamespaceScope {
	return NamespaceScope{scope: newScope(parent)}
}

// StartTag describes the start tag of an element as ToXML writes it. All names
// are qualified names as they appear in the output; values are not escaped.
type StartTag struct {
	// Name is the element name, with prefix if there is one.
	Name string
	// Namespaces are the namespace declarations ("xmlns" or "xmlns:prefix"),
	// sorted by prefix.
	Namespaces []xml.Attr
	// Attributes are the other attributes in document order.
	Attributes []xml.Attr
}

// StartTag returns the start tag of elt written inside scope, with the
// namespace declarations that are needed there, and the scope for the
// children of elt.
func (elt *Element) StartTag(scope NamespaceScope) (StartTag, NamespaceScope) {
	tag, inner := elt.startTag(scope.scope)
	return tag, NamespaceScope{scope: inner}
}

// startTag returns the start tag of elt inside scope and the scope inside elt.
func (elt *Element) startTag(scope nsScope) (StartTag, nsScope) {
	eltname := elt.Name
	if elt.Prefix != "" {
		eltname = elt.Prefix + ":" + eltname
	}

	// Element.Namespaces has all namespaces in scope for a parsed element, but
	// possibly only some of them for others. Therefore a missing prefix means
	// "same as in the parent element".
	st := startTag{elt: elt, scope: scope, prefixes: []string{elt.Prefix}}
	for prefix, uri := range elt.Namespaces {
		// These two cannot be declared.
		if prefix != "xml" && prefix != "xmlns" {
			st.declare(prefix, uri)
		}
	}
	for _, att := range elt.attributes {
		if prefix, ok := att.declaration(); ok {
			if _, own := elt.Namespaces[prefix]; !own {
				st.declare(prefix, att.Value)
			}
		}
	}
	st.inherit(elt.Prefix)
	attnames := make([]string, len(elt.attributes)) // "" for declarations
	for i, att := range elt.attributes {
		if _, ok := att.declaration(); !ok {
			attnames[i] = st.attributeName(att)
		}
	}

	tag := StartTag{Name: eltname}
	// Sort namespace prefixes for deterministic output.
	for _, prefix := range slices.Sorted(maps.Keys(st.added)) {
		name := "xmlns"
		if prefix != "" {
			name = "xmlns:" + prefix
		}
		tag.Namespaces = append(tag.Namespaces, xml.Attr{Name: xml.Name{Local: name}, Value: st.added[prefix]})
	}
	for i, att := range elt.attributes {
		if attnames[i] != "" {
			tag.Attributes = append(tag.Attributes, xml.Attr{Name: xml.Name{Local: attnames[i]}, Value: att.Value})
		}
	}
	return tag, st.scope
}

// CharData is a string
type CharData struct {
	ID       int
	Contents string
}

// toxml returns the XML representation of the string.
func (cd CharData) toxml(scope nsScope) string {
	return EscapeText(string(cd.Contents))
}

func (cd CharData) setParent(n XMLNode) {
	// dummy
}

// Children is a dummy function
func (cd CharData) Children() []XMLNode {
	return nil
}

// getID returns the ID of this node
func (cd CharData) getID() int {
	return cd.ID
}

// GetID returns the ID of this node.
func (cd CharData) GetID() int {
	return cd.ID
}

// Comment is a string
type Comment struct {
	ID       int
	Contents string
}

// toxml returns the XML representation of the comment.
func (cmt Comment) toxml(scope nsScope) string {
	return "<!--" + cmt.Contents + "-->"
}

func (cmt Comment) setParent(n XMLNode) {
	// dummy
}

// Children is a dummy function
func (cmt Comment) Children() []XMLNode {
	return nil
}

// getID returns the ID of this node
func (cmt Comment) getID() int {
	return cmt.ID
}

// GetID returns the ID of this node.
func (cmt Comment) GetID() int {
	return cmt.ID
}

// ProcInst is a string
type ProcInst struct {
	ID     int
	Target string
	Inst   []byte
}

// toxml returns the XML representation of the string.
func (pi ProcInst) toxml(scope nsScope) string {
	return "<?" + pi.Target + " " + string(pi.Inst) + "?>"
}

func (pi ProcInst) setParent(n XMLNode) {
	// dummy
}

// Children is a dummy function
func (pi ProcInst) Children() []XMLNode {
	return nil
}

// getID returns the ID of this node
func (pi ProcInst) getID() int {
	return pi.ID
}

// GetID returns the ID of this node.
func (pi ProcInst) GetID() int {
	return pi.ID
}

// NamespaceNode represents an XPath namespace node (prefix → URI binding).
type NamespaceNode struct {
	ID     int
	Prefix string // namespace prefix ("" for default namespace)
	URI    string // namespace URI
}

func (ns NamespaceNode) toxml(scope nsScope) string {
	return "" // namespace nodes have no XML serialization
}

func (ns NamespaceNode) setParent(n XMLNode) {}

// Children returns nil — namespace nodes have no children.
func (ns NamespaceNode) Children() []XMLNode { return nil }

func (ns NamespaceNode) getID() int { return ns.ID }

// GetID returns the ID of this node.
func (ns NamespaceNode) GetID() int { return ns.ID }

// Stringvalue returns the namespace URI.
func (ns NamespaceNode) Stringvalue() string { return ns.URI }

// XMLDocument represents an XML file for decoding
type XMLDocument struct {
	ID       int
	children []XMLNode
}

func (xr XMLDocument) String() string {
	return "<xmldoc>"
}

// Stringvalue returns the string value of the document node (concatenation of
// all descendant text nodes), analogous to Element.Stringvalue().
func (xr *XMLDocument) Stringvalue() string {
	var sb strings.Builder
	for _, cld := range xr.children {
		switch t := cld.(type) {
		case CharData:
			sb.WriteString(t.Contents)
		case *Element:
			t.appendStringvalue(&sb)
		}
	}
	return sb.String()
}

// Append appends an XML node to the document.
func (xr *XMLDocument) Append(n XMLNode) {
	xr.children = append(xr.children, n)
	n.setParent(xr)
}

// Children returns all child nodes from elt
func (xr *XMLDocument) Children() []XMLNode {
	return xr.children
}

// Root returns the root node of the document
func (xr *XMLDocument) Root() (*Element, error) {
	for _, c := range xr.children {
		if elt, ok := c.(*Element); ok {
			return elt, nil
		}
	}
	return nil, fmt.Errorf("cannot find root element")
}

// ToXML returns a valid XML document
func (xr *XMLDocument) ToXML() string {
	return xr.toxml(newScope(nil))
}

func (xr *XMLDocument) setParent(n XMLNode) {
	// dummy,TODO error handling: document must not have a parent
}

// getID returns the ID of this node
func (xr XMLDocument) getID() int {
	return xr.ID
}

// GetID returns the ID of this node.
func (xr XMLDocument) GetID() int {
	return xr.ID
}

// toxml returns the XML representation of the document.
func (xr *XMLDocument) toxml(scope nsScope) string {
	var sb strings.Builder
	for _, v := range xr.children {
		sb.WriteString(v.toxml(scope))
	}
	return sb.String()
}

// lookupNamespace returns the namespace URI for the prefix of an attribute.
// Like encoding/xml, it returns the prefix itself if that is not declared.
func lookupNamespace(namespaces map[string]string, prefix string) string {
	if prefix == "xml" {
		return xmlNamespace
	}
	if uri, ok := namespaces[prefix]; ok {
		return uri
	}
	return prefix
}

// checkEndElement returns an error if name does not close the innermost open
// element. Decoder.RawToken leaves this check to the caller. The names are
// the lexical ones, with the prefix in Space.
func checkEndElement(open []xml.Name, name xml.Name) error {
	if len(open) == 0 {
		return fmt.Errorf("unexpected end element </%s>", name.Local)
	}
	start := open[len(open)-1]
	if start.Local != name.Local {
		return fmt.Errorf("element <%s> closed by </%s>", start.Local, name.Local)
	}
	if start.Space != name.Space {
		return fmt.Errorf("element <%s> in space %s closed by </%s> in space %s",
			start.Local, spaceName(start.Space), name.Local, spaceName(name.Space))
	}
	return nil
}

func spaceName(space string) string {
	if space == "" {
		return `""`
	}
	return space
}

// Parse reads the XML file from r. r is not closed.
//
// The prefixes of elements and attributes are those used in the document.
// Undeclared prefixes are not an error.
func Parse(r io.Reader) (*XMLDocument, error) {
	var err error
	var tok xml.Token

	var cur XMLNode
	doc := &XMLDocument{ID: newID()}
	eltstack := []XMLNode{doc}
	cur = doc
	dec := xml.NewDecoder(r)
	dec.CharsetReader = charsetReader
	var open []xml.Name // names of the open elements, with the prefix in Space
	syntaxError := func(msg string) error {
		line, _ := dec.InputPos()
		return &xml.SyntaxError{Msg: msg, Line: line}
	}

	for {
		// Token would replace the prefixes by the namespace URIs.
		tok, err = dec.RawToken()
		if err == io.EOF {
			if len(open) > 0 {
				return nil, syntaxError("unexpected EOF")
			}
			break
		}
		if err != nil {
			return nil, err
		}
		switch v := tok.(type) {
		case xml.StartElement:
			tmp := NewElement()
			tmp.ID = newID()
			if c, ok := cur.(*Element); ok {
				for k, v := range c.Namespaces {
					tmp.Namespaces[k] = v
				}
			}
			tmp.Line, tmp.Pos = dec.InputPos()
			tmp.Name = v.Name.Local
			tmp.Prefix = v.Name.Space
			tmp.Parent = cur

			for _, att := range v.Attr {
				if att.Name.Space == "" && att.Name.Local == "xmlns" {
					tmp.Namespaces[""] = att.Value
				} else if att.Name.Space == "xmlns" {
					tmp.Namespaces[att.Name.Local] = att.Value
				}
			}
			// The declarations apply to all attributes, also to those before.
			for _, att := range v.Attr {
				prefix := att.Name.Space
				if prefix == "xmlns" || prefix == "" && att.Name.Local == "xmlns" {
					continue
				}
				if prefix != "" {
					att.Name.Space = lookupNamespace(tmp.Namespaces, prefix)
				}
				tmp.attributes = append(tmp.attributes, attribute{Attr: att, prefix: prefix, id: newID()})
			}

			if c, ok := cur.(Appender); ok {
				c.Append(tmp)
			}
			cur = tmp
			eltstack = append(eltstack, cur)
			open = append(open, v.Name)
		case xml.CharData:
			// Skip whitespace-only text nodes at the document level —
			// only elements, PIs, and comments are allowed as document children.
			if _, isDoc := cur.(*XMLDocument); isDoc && strings.TrimSpace(string(v)) == "" {
				continue
			}
			cd := CharData{ID: newID(), Contents: string(v)}
			if c, ok := cur.(Appender); ok {
				c.Append(cd)
			}
		case xml.ProcInst:
			// The Go XML decoder returns the XML declaration as a ProcInst
			// with target "xml", but it is not a processing instruction.
			if v.Target == "xml" {
				continue
			}
			cp := v.Copy()
			pi := ProcInst{ID: newID(), Target: cp.Target, Inst: cp.Inst}
			if c, ok := cur.(Appender); ok {
				c.Append(pi)
			}
		case xml.Comment:
			cmt := Comment{ID: newID(), Contents: string(v)}
			if c, ok := cur.(Appender); ok {
				c.Append(cmt)
			}
		case xml.EndElement:
			if err := checkEndElement(open, v.Name); err != nil {
				return nil, syntaxError(err.Error())
			}
			open = open[:len(open)-1]
			cur, eltstack = eltstack[len(eltstack)-2], eltstack[:len(eltstack)-1]
		}
	}
	return doc, nil
}

// EscapeAttr escapes a string for use in a double-quoted attribute value:
// &, < and " are replaced by their entities.
func EscapeAttr(in string) string {
	return attrEntitiesReplacer.Replace(in)
}

// EscapeText escapes a string for use in character data: & and < are
// replaced by their entities, > only within the sequence ]]>.
func EscapeText(in string) string {
	return textEntitiesReplacer.Replace(in)
}

// SortByDocumentOrder sorts the nodes by document order.
type SortByDocumentOrder []XMLNode

func (xn SortByDocumentOrder) Len() int      { return len(xn) }
func (xn SortByDocumentOrder) Swap(i, j int) { xn[i], xn[j] = xn[j], xn[i] }
func (xn SortByDocumentOrder) Less(i, j int) bool {
	return xn[i].getID() < xn[j].getID()
}

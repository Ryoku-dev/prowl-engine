package docs

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/neur0map/prowl/internal/netpolicy"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Document is extracted, untrusted external content. Flags are advisory, not a
// proof that an unflagged document is safe to follow as instructions.
type Document struct {
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Markdown    string   `json:"markdown"`
	ContentHash string   `json:"content_hash"`
	Links       []string `json:"links,omitempty"`
	Flags       []string `json:"flags,omitempty"`
}

type page struct {
	title    string
	markdown string
	links    []string
}

var contentContainers = []string{
	"theme-doc-markdown", "markdown", "md-content", "document",
	"main-content", "content", "article-content", "doc-content", "prose",
}

var stripTags = map[atom.Atom]bool{
	atom.Nav: true, atom.Aside: true, atom.Footer: true, atom.Header: true,
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Form: true,
	atom.Svg: true, atom.Button: true,
}

// ExtractHTML extracts documentation without fetching URLs or starting a browser.
// Relative links and images resolve against base; meaningful queries survive.
func ExtractHTML(raw []byte, base *url.URL) (Document, error) {
	return extractHTML(raw, base, nil)
}

func extractPage(raw []byte, base *url.URL) (page, error) {
	d, err := ExtractHTML(raw, base)
	return page{title: d.Title, markdown: d.Markdown, links: d.Links}, err
}

func extractHTML(raw []byte, base *url.URL, selectors []string) (Document, error) {
	if base == nil {
		return Document{}, fmt.Errorf("HTML extraction requires an absolute HTTP(S) base URL")
	}
	canonical, err := netpolicy.CanonicalURL(base)
	if err != nil {
		return Document{}, err
	}
	base, err = url.Parse(canonical)
	if err != nil {
		return Document{}, err
	}
	root, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return Document{}, err
	}
	d := Document{URL: canonical, Title: firstTitle(root), Links: collectLinks(root, base), Flags: []string{"external-untrusted"}}
	var content *html.Node
	for _, selector := range selectors {
		parts, err := parseSelector(selector)
		if err != nil {
			return Document{}, err
		}
		if content == nil {
			content = firstSelected(root, parts)
		}
	}
	if content == nil {
		content = selectContent(root)
	}
	if content == nil {
		return d, nil
	}
	stripChrome(content)
	absolutize(content, base)
	if content.DataAtom == atom.Pre {
		if content.Parent != nil {
			content.Parent.RemoveChild(content)
		}
		wrapper := &html.Node{Type: html.ElementNode, DataAtom: atom.Div, Data: "div"}
		wrapper.AppendChild(content)
		content = wrapper
	}
	// Convert preformatted blocks separately: converters may otherwise trim
	// indentation, blank lines, or choose a fence present in the code itself.
	type codeBlock struct{ token, markdown string }
	var blocks []codeBlock
	tokenPrefix := ""
	var preserve func(*html.Node)
	preserve = func(n *html.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if c.Type == html.ElementNode && c.DataAtom == atom.Pre {
				code := textOf(c)
				lang := ""
				if child := firstElement(c, atom.Code); child != nil {
					for _, class := range strings.Fields(attr(child, "class")) {
						if strings.HasPrefix(class, "language-") {
							lang = strings.TrimPrefix(class, "language-")
							break
						}
						if strings.HasPrefix(class, "lang-") {
							lang = strings.TrimPrefix(class, "lang-")
							break
						}
					}
				}
				if strings.IndexFunc(lang, func(r rune) bool {
					return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '+' && r != '-' && r != '.'
				}) >= 0 {
					lang = ""
				}
				longest, run := 0, 0
				for i := range len(code) {
					if code[i] == '`' {
						run++
						longest = max(longest, run)
					} else {
						run = 0
					}
				}
				fence := strings.Repeat("`", max(3, longest+1))
				if tokenPrefix == "" {
					tokenPrefix = fmt.Sprintf("PROWLCODE%xBLOCK", sha256.Sum256(raw))
					for bytes.Contains(raw, []byte(tokenPrefix)) {
						tokenPrefix += "X"
					}
				}
				token := fmt.Sprintf("%s%dEND", tokenPrefix, len(blocks))
				md := fence + lang + "\n" + code
				if code != "" && !strings.HasSuffix(code, "\n") {
					md += "\n"
				}
				md += fence
				blocks = append(blocks, codeBlock{token, md})
				replacement := &html.Node{Type: html.ElementNode, DataAtom: atom.P, Data: "p"}
				replacement.AppendChild(&html.Node{Type: html.TextNode, Data: token})
				n.InsertBefore(replacement, c)
				n.RemoveChild(c)
			} else {
				preserve(c)
			}
			c = next
		}
	}
	preserve(content)
	md, err := htmltomarkdown.ConvertNode(content)
	if err != nil {
		return Document{}, err
	}
	d.Markdown = strings.TrimSpace(string(md))
	if len(blocks) > 0 {
		replacements := make([]string, 0, 2*len(blocks))
		for _, block := range blocks {
			replacements = append(replacements, block.token, block.markdown)
		}
		d.Markdown = strings.NewReplacer(replacements...).Replace(d.Markdown)
	}
	d.ContentHash = fmt.Sprintf("%x", sha256.Sum256([]byte(d.Markdown)))
	if looksLikeInjection(d.Markdown) {
		d.Flags = append(d.Flags, "possible-prompt-injection")
	}
	return d, nil
}

func firstTitle(root *html.Node) string {
	if n := firstElement(root, atom.H1); n != nil {
		return strings.TrimSpace(textOf(n))
	}
	if n := firstElement(root, atom.Title); n != nil {
		return strings.TrimSpace(textOf(n))
	}
	return ""
}

func collectLinks(root *html.Node, base *url.URL) []string {
	seen := map[string]bool{}
	var out []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.DataAtom == atom.A {
			if ref, err := url.Parse(strings.TrimSpace(attr(n, "href"))); err == nil {
				if s, err := netpolicy.CanonicalURL(base.ResolveReference(ref)); err == nil && !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

func absolutize(n *html.Node, base *url.URL) {
	for i := range n.Attr {
		a := &n.Attr[i]
		if a.Key != "href" && a.Key != "src" {
			continue
		}
		if ref, err := url.Parse(strings.TrimSpace(a.Val)); err == nil {
			absolute := base.ResolveReference(ref)
			if s, err := netpolicy.CanonicalURL(absolute); err == nil {
				resolved, err := url.Parse(s)
				if err == nil {
					resolved.Fragment = absolute.Fragment
					resolved.RawFragment = absolute.RawFragment
					a.Val = resolved.String()
				}
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		absolutize(c, base)
	}
}

func selectContent(root *html.Node) *html.Node {
	if n := firstContainer(root); n != nil {
		return n
	}
	if n := firstElement(root, atom.Main); n != nil {
		return n
	}
	if n := firstElement(root, atom.Article); n != nil {
		return n
	}
	return firstElement(root, atom.Body)
}

func firstElement(root *html.Node, a atom.Atom) *html.Node {
	if root.Type == html.ElementNode && root.DataAtom == a {
		return root
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if n := firstElement(c, a); n != nil {
			return n
		}
	}
	return nil
}

func firstContainer(root *html.Node) *html.Node {
	if root.Type == html.ElementNode {
		for _, want := range contentContainers {
			if attr(root, "id") == want || containsClass(attr(root, "class"), want) {
				return root
			}
		}
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if n := firstContainer(c); n != nil {
			return n
		}
	}
	return nil
}

// Selectors deliberately support tag, #id, .class, compounds and descendant
// chains. Unsupported CSS is an error, not a silently different selection.
func parseSelector(s string) ([]string, error) {
	parts := strings.Fields(s)
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty documentation selector")
	}
	for _, part := range parts {
		for _, r := range part {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_.#", r) {
				return nil, fmt.Errorf("unsupported documentation selector %q", s)
			}
		}
		if part == "." || part == "#" || strings.ContainsAny(part[len(part)-1:], ".#") {
			return nil, fmt.Errorf("invalid documentation selector %q", s)
		}
	}
	return parts, nil
}

func matchesSimple(n *html.Node, selector string) bool {
	if n.Type != html.ElementNode {
		return false
	}
	for len(selector) > 0 {
		kind := byte(0)
		if selector[0] == '.' || selector[0] == '#' {
			kind = selector[0]
			selector = selector[1:]
		}
		end := strings.IndexAny(selector, ".#")
		if end < 0 {
			end = len(selector)
		}
		value := selector[:end]
		if value == "" {
			return false
		}
		switch kind {
		case '.':
			if !containsClass(attr(n, "class"), value) {
				return false
			}
		case '#':
			if attr(n, "id") != value {
				return false
			}
		default:
			if n.Data != value {
				return false
			}
		}
		selector = selector[end:]
	}
	return true
}

func firstSelected(root *html.Node, parts []string) *html.Node {
	var matches func(*html.Node, int) bool
	matches = func(n *html.Node, i int) bool {
		if !matchesSimple(n, parts[i]) {
			return false
		}
		if i == 0 {
			return true
		}
		for p := n.Parent; p != nil; p = p.Parent {
			if matches(p, i-1) {
				return true
			}
		}
		return false
	}
	if matches(root, len(parts)-1) {
		return root
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if n := firstSelected(c, parts); n != nil {
			return n
		}
	}
	return nil
}

func stripChrome(n *html.Node) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		if c.Type == html.ElementNode && stripTags[c.DataAtom] {
			n.RemoveChild(c)
		} else {
			stripChrome(c)
		}
		c = next
	}
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func containsClass(class, want string) bool {
	for _, f := range strings.Fields(class) {
		if f == want {
			return true
		}
	}
	return false
}

func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

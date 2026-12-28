package appsetup

import (
	"bytes"
	"errors"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

func parseDokuWikiHTML(raw []byte) (*html.Node, error) {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("DokuWiki setup response HTML was invalid")
	}
	return doc, nil
}

func attrValue(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, want string) bool {
	for _, cls := range strings.Fields(attrValue(n, "class")) {
		if cls == want {
			return true
		}
	}
	return false
}

func findElementByID(root *html.Node, id string) *html.Node {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if n.Type == html.ElementNode && attrValue(n, "id") == id {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return found
}

func hasElementByID(root *html.Node, id string) bool {
	return findElementByID(root, id) != nil
}

func hasDokuWikiInstallerForm(doc *html.Node) bool {
	var found bool
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found {
			return
		}
		if n.Type == html.ElementNode && n.Data == "form" {
			fields := map[string]bool{}
			collectFieldNames(n, fields)
			if fields["d[title]"] && fields["d[acl]"] && fields["d[superuser]"] && fields["d[policy]"] {
				found = true
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return found
}

func collectFieldNames(root *html.Node, out map[string]bool) {
	if root.Type == html.ElementNode && (root.Data == "input" || root.Data == "select") {
		if name := attrValue(root, "name"); name != "" {
			out[name] = true
		}
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		collectFieldNames(c, out)
	}
}

func extractDokuWikiTopClasses(doc *html.Node) map[string]bool {
	out := map[string]bool{}
	target := findElementByID(doc, "dokuwiki__top")
	if target == nil {
		var walk func(*html.Node)
		walk = func(n *html.Node) {
			if target != nil {
				return
			}
			if n.Type == html.ElementNode && hasClass(n, "dokuwiki") {
				for _, cls := range strings.Fields(attrValue(n, "class")) {
					if strings.HasPrefix(cls, "mode_") {
						target = n
						return
					}
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(doc)
	}
	if target != nil {
		for _, cls := range strings.Fields(attrValue(target, "class")) {
			out[cls] = true
		}
	}
	return out
}

func extractFormHiddenInputs(doc *html.Node, formID string) map[string]string {
	out := map[string]string{}
	form := findElementByID(doc, formID)
	if form == nil {
		return out
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "input" && strings.EqualFold(attrValue(n, "type"), "hidden") {
			if name := attrValue(n, "name"); name != "" {
				out[name] = attrValue(n, "value")
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(form)
	return out
}

func extractDokuWikiLogoutSectok(doc *html.Node) string {
	var token string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if token != "" {
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			if href := attrValue(n, "href"); href != "" {
				if parsed, err := url.Parse(href); err == nil {
					q := parsed.Query()
					if q.Get("do") == "logout" {
						if candidate := strings.TrimSpace(q.Get("sectok")); candidate != "" {
							token = candidate
							return
						}
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return token
}

func matchesDokuWikiLoggedInUser(doc *html.Node, expectedUsername string) bool {
	root := findElementByID(doc, "dokuwiki__usertools")
	if root == nil {
		root = doc
	}
	var matched bool
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if matched {
			return
		}
		if n.Type == html.ElementNode && n.Data == "li" && hasClass(n, "user") {
			bdis := collectElementTexts(n, "bdi")
			if len(bdis) > 0 && strings.EqualFold(strings.TrimSpace(bdis[len(bdis)-1]), expectedUsername) {
				matched = true
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return matched
}

func collectElementTexts(root *html.Node, tag string) []string {
	var out []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == tag {
			out = append(out, nodeText(n))
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func hasDokuWikiAdminMenuTasks(doc *html.Node) bool {
	var uiAdmin *html.Node
	var findAdmin func(*html.Node)
	findAdmin = func(n *html.Node) {
		if uiAdmin != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "div" && hasClass(n, "ui-admin") {
			uiAdmin = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findAdmin(c)
		}
	}
	findAdmin(doc)
	if uiAdmin == nil {
		return false
	}
	pages := map[string]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			if parsed, err := url.Parse(attrValue(n, "href")); err == nil {
				q := parsed.Query()
				if q.Get("do") == "admin" {
					if page := strings.TrimSpace(q.Get("page")); page != "" {
						pages[page] = true
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(uiAdmin)
	return pages["acl"] && pages["usermanager"] && pages["config"]
}

func extractDokuWikiAdminVersion(doc *html.Node) string {
	versionNode := findElementByID(doc, "admin__version")
	if versionNode == nil {
		return ""
	}
	var b strings.Builder
	for c := versionNode.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "br" {
			break
		}
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return strings.TrimSpace(b.String())
}

func dokuWikiReleaseToken(versionLine string) string {
	fields := strings.Fields(versionLine)
	if len(fields) == 0 {
		return ""
	}
	if strings.EqualFold(fields[0], "Release") {
		if len(fields) < 2 {
			return ""
		}
		return strings.Trim(fields[1], `"'`)
	}
	return strings.Trim(fields[0], `"'`)
}

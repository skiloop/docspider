package crawler

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"log"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	readability "github.com/go-shiori/go-readability"
	"github.com/gocolly/colly/v2"
	"github.com/gocolly/colly/v2/extensions"
)

type Options struct {
	StartURL        string
	OutputDir       string
	ContentSelector string
	AllowPathPrefix string
	Concurrency     int

	Delay   time.Duration
	Verbose bool
}

func Run(opts Options) error {
	startURL, err := url.Parse(opts.StartURL)
	if err != nil {
		return fmt.Errorf("invalid --start-url: %w", err)
	}
	if startURL.Scheme == "" || startURL.Host == "" {
		return fmt.Errorf("invalid --start-url: URL must include scheme and host")
	}
	if opts.Concurrency <= 0 {
		return fmt.Errorf("invalid --concurrency: must be greater than 0")
	}
	if opts.Delay < 0 {
		return fmt.Errorf("invalid --delay: must be greater than or equal to 0")
	}

	allowPrefix := normalizePrefix(opts.AllowPathPrefix)
	if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	c := colly.NewCollector(
		colly.AllowedDomains(startURL.Hostname()),
		colly.Async(true),
	)
	var scheduled sync.Map
	var fetched sync.Map

	if err := c.Limit(&colly.LimitRule{
		DomainGlob:  "*",
		Parallelism: opts.Concurrency,
		Delay:       opts.Delay,
	}); err != nil {
		return fmt.Errorf("set concurrency limit failed: %w", err)
	}
	extensions.Referer(c)
	extensions.RandomUserAgent(c)

	c.OnRequest(func(r *colly.Request) {
		if opts.Verbose {
			log.Printf("visiting: %s", r.URL.String())
		}
	})

	c.OnHTML("a[href]", func(e *colly.HTMLElement) {
		absolute := e.Request.AbsoluteURL(e.Attr("href"))
		if absolute == "" {
			return
		}
		target, err := url.Parse(absolute)
		if err != nil {
			if opts.Verbose {
				log.Printf("skip invalid link: %q: %v", absolute, err)
			}
			return
		}
		if !isAllowedURL(startURL, target, allowPrefix) {
			return
		}
		canonical, err := canonicalizeURL(target)
		if err != nil {
			if opts.Verbose {
				log.Printf("skip uncanonicalizable link %q: %v", target.String(), err)
			}
			return
		}
		if _, exists := scheduled.LoadOrStore(canonical, struct{}{}); exists {
			return
		}
		if err := e.Request.Visit(canonical); err != nil && !strings.Contains(err.Error(), "already visited") {
			log.Printf("visit failed for %s: %v", target.String(), err)
		}
	})

	c.OnResponse(func(r *colly.Response) {
		if !isAllowedURL(startURL, r.Request.URL, allowPrefix) {
			return
		}
		contentType := strings.ToLower(r.Headers.Get("Content-Type"))
		if contentType != "" && !strings.Contains(contentType, "text/html") {
			if opts.Verbose {
				log.Printf("skip non-html content: %s (%s)", r.Request.URL.String(), contentType)
			}
			return
		}
		canonical, err := canonicalizeURL(r.Request.URL)
		if err != nil {
			log.Printf("canonicalize failed for %s: %v", r.Request.URL.String(), err)
			return
		}
		if _, exists := fetched.LoadOrStore(canonical, struct{}{}); exists {
			return
		}
		canonicalURL, err := url.Parse(canonical)
		if err != nil {
			log.Printf("parse canonical URL failed for %s: %v", canonical, err)
			return
		}

		title, content, err := extractContent(r.Body, canonicalURL, opts.ContentSelector)
		if err != nil {
			log.Printf("extract failed for %s: %v", r.Request.URL.String(), err)
			return
		}
		if strings.TrimSpace(content) == "" {
			if opts.Verbose {
				log.Printf("skip empty content: %s", r.Request.URL.String())
			}
			return
		}

		outPath := pathFromURL(opts.OutputDir, canonicalURL)
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			log.Printf("mkdir failed for %s: %v", outPath, err)
			return
		}
		md := buildMarkdown(title, r.Request.URL.String(), content)
		if err := os.WriteFile(outPath, []byte(md), 0o644); err != nil {
			log.Printf("write failed for %s: %v", outPath, err)
			return
		}
		if opts.Verbose {
			log.Printf("saved: %s -> %s", r.Request.URL.String(), outPath)
		}
	})

	c.OnError(func(r *colly.Response, err error) {
		if err != nil && strings.Contains(err.Error(), "already visited") {
			return
		}
		if r != nil && r.Request != nil {
			log.Printf("request failed: %s: %v", r.Request.URL.String(), err)
			return
		}
		log.Printf("request failed: %v", err)
	})

	startCanonical, err := canonicalizeURL(startURL)
	if err != nil {
		return fmt.Errorf("canonicalize start URL failed: %w", err)
	}
	scheduled.Store(startCanonical, struct{}{})
	if err := c.Visit(startCanonical); err != nil {
		return fmt.Errorf("start crawl failed: %w", err)
	}
	c.Wait()
	return nil
}

func normalizePrefix(prefix string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return ""
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	return strings.TrimSuffix(prefix, "/")
}

func isAllowedURL(startURL, target *url.URL, allowPrefix string) bool {
	if !strings.EqualFold(startURL.Hostname(), target.Hostname()) {
		return false
	}
	if allowPrefix == "" {
		return true
	}
	path := target.EscapedPath()
	if path == "" {
		path = "/"
	}
	return strings.HasPrefix(path, allowPrefix)
}

func extractContent(body []byte, pageURL *url.URL, selector string) (string, string, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	title := strings.TrimSpace(doc.Find("title").First().Text())
	if title == "" {
		title = "Untitled"
	}

	if strings.TrimSpace(selector) != "" {
		selected := strings.TrimSpace(doc.Find(selector).First().Text())
		if selected != "" {
			return title, selected, nil
		}
	}

	article, err := readability.FromReader(bytes.NewReader(body), pageURL)
	if err != nil {
		return title, "", err
	}
	return title, strings.TrimSpace(article.TextContent), nil
}

func pathFromURL(outputDir string, u *url.URL) string {
	cleanPath := filepath.Clean(strings.TrimPrefix(u.EscapedPath(), "/"))
	if cleanPath == "." {
		cleanPath = ""
	}
	suffix := querySuffix(u.RawQuery)

	if strings.HasSuffix(u.Path, "/") || cleanPath == "" {
		if cleanPath == "" {
			return filepath.Join(outputDir, "index"+suffix+".md")
		}
		return filepath.Join(outputDir, cleanPath, "index"+suffix+".md")
	}
	return filepath.Join(outputDir, cleanPath+suffix+".md")
}

func buildMarkdown(title, pageURL, content string) string {
	var sb strings.Builder
	sb.WriteString("# ")
	sb.WriteString(strings.TrimSpace(title))
	sb.WriteString("\n\n")
	sb.WriteString("Source: ")
	sb.WriteString(pageURL)
	sb.WriteString("\n\n")
	sb.WriteString(strings.TrimSpace(content))
	sb.WriteString("\n")
	return sb.String()
}

func canonicalizeURL(u *url.URL) (string, error) {
	if u == nil {
		return "", fmt.Errorf("url is nil")
	}
	c := *u
	if c.Scheme == "" || c.Host == "" {
		return "", fmt.Errorf("url must include scheme and host")
	}

	c.Fragment = ""
	c.Host = normalizeHost(c.Scheme, c.Hostname(), c.Port())
	c.Path = normalizePath(c.Path)
	c.RawPath = ""

	q := c.Query()
	for key := range q {
		lower := strings.ToLower(key)
		if shouldDropQueryKey(lower) {
			q.Del(key)
			continue
		}
		values := q[key]
		sort.Strings(values)
		q[key] = values
	}
	c.RawQuery = q.Encode()
	return c.String(), nil
}

func normalizeHost(scheme, host, port string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if port == "" {
		return host
	}
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		return host
	}
	return host + ":" + port
}

func normalizePath(rawPath string) string {
	if rawPath == "" {
		return "/"
	}
	cleaned := path.Clean(rawPath)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	if cleaned != "/" {
		cleaned = strings.TrimSuffix(cleaned, "/")
	}
	return cleaned
}

func shouldDropQueryKey(lowerKey string) bool {
	if strings.HasPrefix(lowerKey, "utm_") {
		return true
	}
	switch lowerKey {
	case "spm", "fbclid", "gclid":
		return true
	default:
		return false
	}
}

func querySuffix(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	sum := sha1.Sum([]byte(rawQuery))
	return "_q_" + hex.EncodeToString(sum[:4])
}

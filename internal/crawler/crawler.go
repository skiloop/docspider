package crawler

import (
	"bytes"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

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
	Verbose         bool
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

	allowPrefix := normalizePrefix(opts.AllowPathPrefix)
	if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	c := colly.NewCollector(
		colly.AllowedDomains(startURL.Hostname()),
		colly.Async(true),
	)
	if err := c.Limit(&colly.LimitRule{
		DomainGlob:  "*",
		Parallelism: opts.Concurrency,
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
		if err := e.Request.Visit(target.String()); err != nil && !strings.Contains(err.Error(), "already visited") {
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

		title, content, err := extractContent(r.Body, r.Request.URL, opts.ContentSelector)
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

		outPath := pathFromURL(opts.OutputDir, r.Request.URL)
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

	if err := c.Visit(startURL.String()); err != nil {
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

	if strings.HasSuffix(u.Path, "/") || cleanPath == "" {
		if cleanPath == "" {
			return filepath.Join(outputDir, "index.md")
		}
		return filepath.Join(outputDir, cleanPath, "index.md")
	}
	return filepath.Join(outputDir, cleanPath+".md")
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

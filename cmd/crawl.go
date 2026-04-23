package cmd

import (
	"fmt"

	"github.com/skiloop/docspider/internal/crawler"
	"github.com/spf13/cobra"
)

var crawlOptions crawler.Options

var crawlCmd = &cobra.Command{
	Use:   "crawl",
	Short: "Crawl a start URL and export pages to markdown",
	RunE: func(cmd *cobra.Command, args []string) error {
		if crawlOptions.StartURL == "" {
			return fmt.Errorf("--start-url is required")
		}
		return crawler.Run(crawlOptions)
	},
}

func init() {
	crawlCmd.Flags().StringVarP(&crawlOptions.StartURL, "start-url", "u", "", "Start URL for crawling")
	crawlCmd.Flags().StringVarP(&crawlOptions.OutputDir, "output", "o", "./output", "Output directory for markdown files")
	crawlCmd.Flags().StringVarP(&crawlOptions.ContentSelector, "content-selector", "c", "", "Optional CSS selector for main content")
	crawlCmd.Flags().StringVarP(&crawlOptions.AllowPathPrefix, "allow-path-prefix", "p", "", "Optional allowed path prefix under the same host")
	crawlCmd.Flags().IntVarP(&crawlOptions.Concurrency, "concurrency", "n", 4, "Maximum number of concurrent requests")
	crawlCmd.Flags().DurationVarP(&crawlOptions.Delay, "delay", "d", 0, "Delay between requests (e.g. 200ms, 1s)")
	crawlCmd.Flags().BoolVarP(&crawlOptions.Verbose, "verbose", "v", true, "Enable verbose crawling logs")

	rootCmd.AddCommand(crawlCmd)
}

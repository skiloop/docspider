package cmd

import "github.com/spf13/cobra"

var rootCmd = &cobra.Command{
	Use:   "docspider",
	Short: "Crawl a single site and save docs as markdown",
}

func Execute() error {
	return rootCmd.Execute()
}

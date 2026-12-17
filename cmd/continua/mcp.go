package main

import "github.com/spf13/cobra"

// mcpCmd is the parent of the MCP commands: serve, and those of engine v2 for the MCP
// servers of an agent (#585). It has no Run, so help lists it once a subcommand is not
// hidden.
func mcpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Connect coding agents to Continua over MCP",
	}
	cmd.AddCommand(mcpServeCmd())
	return cmd
}

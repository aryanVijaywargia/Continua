package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"

	contract "github.com/continua-ai/continua/contracts/generated/go"
	"github.com/continua-ai/continua/internal/engine/shim"
)

// engineCmd is the parent of the commands for engine v2 (#578). They are clients of a running
// server, which is the only writer of the journal.
func engineCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "engine",
		Short: "Manage the engine of a running Continua server",
	}
	policy := &cobra.Command{
		Use:   "policy",
		Short: "Show, test and change the policy for the tool calls of agents",
	}
	policy.AddCommand(policyApplyCmd(), policyShowCmd(), policyTestCmd())
	cmd.AddCommand(policy, gatesCmd(), decideCmd())
	return cmd
}

// engineEnvironment is the help for the settings that continuaServer reads.
const engineEnvironment = `Environment:
  CONTINUA_ENDPOINT    URL of the Continua server (default http://localhost:8080)
  CONTINUA_AUTH_TOKEN  Token of a Continua server that needs one`

// notEnforcedHelp stays until calls:begin uses the verdicts (#595).
const notEnforcedHelp = `Continua does not enforce the verdicts yet. It stores deny and require_approval, and these
calls still run, without an approval.`

// activePolicy is the contract's Policy.
type activePolicy struct {
	contract.Policy
	// Doc keeps the digits of large numbers and the order of the keys, which the generated
	// field loses.
	Doc json.RawMessage `json:"doc"`
}

// policyServer is continuaServer without the project: the policy is for all projects, and a
// request that names a new project creates it.
func policyServer() (shim.Continua, error) {
	server, err := continuaServer()
	server.Project = ""
	return server, err
}

func policyApplyCmd() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "apply -f FILE",
		Short: "Store a policy file as the active policy",
		Long: `Store a YAML or JSON file as the next version of the policy, which makes it active:

  continua engine policy apply -f continua.policy.yaml

The file is the whole policy. It replaces the active one. Runs that started before keep their
version. A file that equals the active policy changes nothing. An unknown field or value is an
error that names its place, and nothing is stored.

` + notEnforcedHelp + `

` + engineEnvironment,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			doc, err := readPolicyFile(cmd.InOrStdin(), file)
			if err != nil {
				return err
			}
			server, err := policyServer()
			if err != nil {
				return err
			}
			var active, stored activePolicy
			if err := server.Do(cmd.Context(), http.MethodGet, "/v1/policy", nil, &active); err != nil {
				return err
			}
			request := struct {
				BaseVersion int64           `json:"base_version"`
				Doc         json.RawMessage `json:"doc"`
			}{active.Version, doc}
			if err := server.Do(cmd.Context(), http.MethodPut, "/v1/policy", request, &stored); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if stored.Version == active.Version {
				fmt.Fprintf(out, "No change: policy version %d has this document.\n", stored.Version)
			} else {
				fmt.Fprintf(out, "Stored policy version %d. New runs use it.\n", stored.Version)
			}
			printPolicyWarnings(out, &stored)
			return nil
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "the policy file, or - for the standard input (required)")
	_ = cmd.MarkFlagRequired("file")
	return cmd
}

func readPolicyFile(stdin io.Reader, path string) (json.RawMessage, error) {
	read := func() ([]byte, error) { return os.ReadFile(path) }
	if path == "-" {
		read = func() ([]byte, error) { return io.ReadAll(stdin) }
	}
	text, err := read()
	if err != nil {
		return nil, fmt.Errorf("read the policy: %w", err)
	}
	if json.Valid(text) {
		return text, nil
	}
	doc, err := yamlToJSON(text)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return doc, nil
}

func printPolicyWarnings(out io.Writer, p *activePolicy) {
	if p.Warnings == nil {
		return
	}
	for _, w := range *p.Warnings {
		place := ""
		if w.Rule != nil {
			place = *w.Rule + ": "
		}
		fmt.Fprintf(out, "warning: %s%s (%s)\n", place, w.Message, w.Code)
	}
}

func policyShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Print the active policy in the format that apply takes",
		Long: `Print the active policy as YAML, which "continua engine policy apply" takes. A policy that YAML
cannot carry is printed as JSON, which apply takes too. The version and the warnings go to the
standard error.

` + notEnforcedHelp + `

` + engineEnvironment,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			server, err := policyServer()
			if err != nil {
				return err
			}
			var active activePolicy
			if err := server.Do(cmd.Context(), http.MethodGet, "/v1/policy", nil, &active); err != nil {
				return err
			}
			text := policyText(active.Doc)
			if active.Version == 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "No policy is stored. This is the built-in one.")
			} else {
				fmt.Fprintf(cmd.ErrOrStderr(), "Policy version %d\n", active.Version)
			}
			printPolicyWarnings(cmd.ErrOrStderr(), &active)
			_, err = cmd.OutOrStdout().Write(text)
			return err
		},
	}
}

// policyText returns the document as YAML, or as JSON when the YAML would not be the same
// document or cannot be written.
func policyText(doc json.RawMessage) []byte {
	if text, err := jsonToYAML(doc); err == nil {
		return text
	}
	var text bytes.Buffer
	if json.Indent(&text, doc, "", "  ") != nil {
		return doc
	}
	text.WriteByte('\n')
	return text.Bytes()
}

func policyTestCmd() *cobra.Command {
	var readOnlyHint bool
	cmd := &cobra.Command{
		Use:   "test SERVER TOOL [ARGS]",
		Short: "Print what the active policy says about a call",
		Long: `Print what the active policy says about a call with the JSON arguments ARGS, by default {}:

  continua engine policy test github merge_pull_request '{"base": "main"}'

` + notEnforcedHelp + `

` + engineEnvironment,
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			arguments := json.RawMessage(`{}`)
			if len(args) == 3 {
				arguments = json.RawMessage(args[2])
			}
			if !json.Valid(arguments) {
				return errors.New("ARGS is not JSON")
			}
			server, err := policyServer()
			if err != nil {
				return err
			}
			request := contract.PolicyTestRequest{Server: args[0], Tool: args[1], Args: arguments, ReadOnlyHint: &readOnlyHint}
			var result contract.PolicyTestResponse
			if err := server.Do(cmd.Context(), http.MethodPost, "/v1/policy:test", request, &result); err != nil {
				return err
			}
			rule := "none, a default decided"
			if result.Rule != nil {
				rule = *result.Rule
			}
			fmt.Fprintf(cmd.OutOrStdout(), "verdict: %s\neffect: %s\nrule: %s\npolicy version: %d\n",
				result.Verdict, result.Effect, rule, result.PolicyVersion)
			if result.GateTimeout != nil && result.OnTimeout != nil {
				fmt.Fprintf(cmd.OutOrStdout(), "gate timeout: %s, then %s\n", *result.GateTimeout, *result.OnTimeout)
			}
			if result.Verdict != contract.PolicyVerdictAllow {
				fmt.Fprintln(cmd.OutOrStdout(), strings.ReplaceAll(notEnforcedHelp, "\n", " "))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&readOnlyHint, "read-only-hint", false, "the MCP server says that the tool only reads")
	return cmd
}

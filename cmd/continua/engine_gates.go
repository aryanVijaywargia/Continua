package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	contract "github.com/continua-ai/continua/contracts/generated/go"
	"github.com/continua-ai/continua/internal/engine/shim"
)

// gatesEnvironment is engineEnvironment with the project: a gate belongs to one.
const gatesEnvironment = engineEnvironment + `
  CONTINUA_PROJECT     Project of the runs (default: the project "default")`

const (
	// gatesPageSize is the most gates that the server lists at once.
	gatesPageSize = 200
	// maxShownArgs is how many characters of the arguments of a call engine gates prints.
	maxShownArgs = 2000
	// exitGateClosed is the exit code of engine decide when the gate took no decision, because
	// it has one, or expired or was cancelled.
	exitGateClosed exitError = 2
)

// gateChoices are the flags of engine decide that a gate of each kind takes. The server checks
// them (internal/engine/gates).
var gateChoices = map[contract.GateKind]string{
	contract.GateKindApproval:   "--approve, --reject",
	contract.GateKindDivergence: "--use-recorded SEQ, --approve, --supply-result JSON, --reject, --go-live",
	contract.GateKindInDoubt:    "--supply-result JSON (it ran), --approve (it did not run: run it), --reject",
}

// shownGate is the contract's Gate.
type shownGate struct {
	contract.Gate
	// Input keeps the digits of large numbers, which the generated field loses.
	Input *struct {
		SizeBytes int64           `json:"size_bytes"`
		Sha256    *string         `json:"sha256"`
		Value     json.RawMessage `json:"value"`
	} `json:"input"`
}

func gatesCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "gates",
		Short: "List the calls that wait for your decision",
		Long: `List the pending gates of the project, the one that expires first at the top. A gate is a call
of an agent that waits for a decision: an approval, a write that differs from the recorded run
of a replay, or a write that may have run. Decide with "continua engine decide ID".

` + gatesEnvironment,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			server, err := continuaServer()
			if err != nil {
				return err
			}
			var answer json.RawMessage
			path := fmt.Sprintf("/v1/gates?status=pending&order=expiry&limit=%d", gatesPageSize)
			if err := server.Do(cmd.Context(), http.MethodGet, path, nil, &answer); err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), answer)
			}
			var list struct {
				Gates []shownGate `json:"gates"`
				Total int         `json:"total"`
			}
			if err := json.Unmarshal(answer, &list); err != nil {
				return fmt.Errorf("read the gates: %w", err)
			}
			printGates(cmd.OutOrStdout(), list.Gates, list.Total, projectName(&server))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON, as GET /v1/gates answers it")
	return cmd
}

// projectName returns the name of the project that the server uses for the requests.
func projectName(server *shim.Continua) string {
	if server.Project == "" {
		return "default"
	}
	return server.Project
}

// printJSON prints the answer of the server with its digits and the order of its keys.
func printJSON(out io.Writer, answer json.RawMessage) error {
	e := json.NewEncoder(out)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	return e.Encode(answer)
}

func printGates(out io.Writer, gates []shownGate, total int, project string) {
	if len(gates) == 0 {
		fmt.Fprintf(out, "No call waits for a decision in the project %s.\n", printable(project))
		return
	}
	for i := range gates {
		if i > 0 {
			fmt.Fprintln(out)
		}
		printGate(out, &gates[i])
	}
	if total > len(gates) {
		fmt.Fprintf(out, "\nThese %d of %d gates expire first.\n", len(gates), total)
	}
}

func printGate(out io.Writer, g *shownGate) {
	then := "then the call is denied"
	if g.OnTimeout == contract.GateTimeoutActionAllow {
		then = "then the call is allowed"
	}
	fmt.Fprintf(out, "%s  %s  %s\n", g.Id, g.Kind, gateTool(&g.Gate))
	fmt.Fprintf(out, "  expires  in %s, %s\n", timeLeft(time.Until(g.ExpiresAt)), then)
	fmt.Fprintf(out, "  run      %s, step %d\n", g.RunId, g.Seq)
	if g.OriginRunId != g.RunId {
		fmt.Fprintf(out, "  held by  run %s\n", g.OriginRunId)
	}
	if g.PolicyRule != nil {
		fmt.Fprintf(out, "  rule     %s\n", printable(*g.PolicyRule))
	}
	if g.Candidates != nil {
		fmt.Fprintf(out, "  recorded steps  %s\n", strings.Trim(fmt.Sprint(*g.Candidates), "[]"))
	}
	fmt.Fprintf(out, "  args     %s\n", gateArgs(g))
	fmt.Fprintf(out, "  choices  %s\n", gateChoices[g.Kind])
}

func gateTool(g *contract.Gate) string {
	switch {
	case g.Tool == nil:
		return fmt.Sprintf("step %d", g.Seq)
	case g.Server == nil:
		return printable(*g.Tool)
	}
	return printable(*g.Server + "/" + *g.Tool)
}

// gateArgs returns the arguments of the call, or says where the rest of them is: nobody must
// approve a call and not know that they saw only a part of it.
func gateArgs(g *shownGate) string {
	switch {
	case g.Input == nil:
		return "not recorded"
	case g.Input.Sha256 != nil:
		return fmt.Sprintf("%d bytes, at /v1/payloads/%s", g.Input.SizeBytes, *g.Input.Sha256)
	}
	text := []rune(plainJSON(g.Input.Value))
	if len(text) <= maxShownArgs {
		return printable(string(text))
	}
	return fmt.Sprintf("%s… (%d more characters: see --json)", printable(string(text[:maxShownArgs])), len(text)-maxShownArgs)
}

// htmlEscapes finds the escapes of JSON text, so that an escaped backslash before "u0026" is none.
var htmlEscapes = regexp.MustCompile(`\\(?:u003c|u003e|u0026|.)`)

// plainJSON returns the JSON text with the characters <, > and &, which the server escapes: a
// person must read "make && make install", and not the codes.
func plainJSON(value json.RawMessage) string {
	return htmlEscapes.ReplaceAllStringFunc(string(value), func(escape string) string {
		switch escape {
		case `\u003c`:
			return "<"
		case `\u003e`:
			return ">"
		case `\u0026`:
			return "&"
		}
		return escape
	})
}

// printable returns text with an escape for each character that does not show, so that the
// arguments of a call cannot change what the terminal shows of it.
func printable(text string) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case unicode.IsPrint(r):
			b.WriteRune(r)
		case r > 0xffff:
			fmt.Fprintf(&b, `\U%08x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

func timeLeft(left time.Duration) string {
	left = max(left, 0).Round(time.Second)
	if left < time.Hour {
		return left.String()
	}
	return fmt.Sprintf("%dh%02dm", int(left.Hours()), int(left.Minutes())%60)
}

func decideCmd() *cobra.Command {
	var approve, reject, goLive, asJSON bool
	var useRecorded int64
	var supplyResult, comment string
	cmd := &cobra.Command{
		Use:   "decide ID",
		Short: "Approve or reject a call that waits, or decide it another way",
		Long: `Decide the gate ID of "continua engine gates":

  continua engine decide 0193… --approve
  continua engine decide 0193… --reject --comment "Not into main."

--approve lets the call run, and --reject denies it: the agent gets the comment. A write of a
replay that differs from the recorded run also takes --use-recorded, --supply-result and
--go-live. A write that may have run also takes --supply-result: look in the target system
first, because --approve runs it again.

The first decision wins. The exit code is 0 when the decision is stored, 2 when the gate has a
decision already, or expired or was cancelled, and 1 for each other problem.

` + gatesEnvironment,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			request := decisionRequest{DecisionID: uuid.NewString(), Comment: comment}
			switch {
			case approve:
				request.Verdict = contract.GateVerdictApprove
			case reject:
				request.Verdict = contract.GateVerdictReject
			case goLive:
				request.Verdict = contract.GateVerdictGoLive
			case cmd.Flags().Changed("use-recorded"):
				request.Verdict, request.CandidateSeq = contract.GateVerdictUseRecorded, &useRecorded
			case cmd.Flags().Changed("supply-result"):
				request.Verdict, request.Result = contract.GateVerdictSupplyResult, json.RawMessage(supplyResult)
				if !json.Valid(request.Result) {
					return errors.New("--supply-result is not JSON")
				}
			default: // such as --approve=false
				return errors.New("choose a decision, such as --approve or --reject")
			}
			return decide(cmd, args[0], &request, asJSON)
		},
	}
	flags := cmd.Flags()
	flags.BoolVar(&approve, "approve", false, "run the call")
	flags.BoolVar(&reject, "reject", false, "deny the call")
	flags.Int64Var(&useRecorded, "use-recorded", 0, "give the call the result of the recorded step `SEQ` (divergence)")
	flags.StringVar(&supplyResult, "supply-result", "", "give the call the result `JSON`, and do not run it (divergence, in_doubt)")
	flags.BoolVar(&goLive, "go-live", false, "run this call and each later one of the replay (divergence)")
	flags.StringVar(&comment, "comment", "", "why; the agent gets the comment of a rejection")
	flags.BoolVar(&asJSON, "json", false, "print the gate as JSON, also when it had a decision already")
	choices := []string{"approve", "reject", "use-recorded", "supply-result", "go-live"}
	cmd.MarkFlagsMutuallyExclusive(choices...)
	cmd.MarkFlagsOneRequired(choices...)
	return cmd
}

// decisionRequest is the contract's GateDecisionRequest, with the digits of a result.
type decisionRequest struct {
	DecisionID   string               `json:"decision_id"`
	Verdict      contract.GateVerdict `json:"verdict"`
	Result       json.RawMessage      `json:"result,omitempty"`
	CandidateSeq *int64               `json:"candidate_seq,omitempty"`
	Comment      string               `json:"comment,omitempty"`
}

func decide(cmd *cobra.Command, id string, request *decisionRequest, asJSON bool) error {
	server, err := continuaServer()
	if err != nil {
		return err
	}
	path := "/v1/gates/" + url.PathEscape(id)
	var answer json.RawMessage
	err = server.Do(cmd.Context(), http.MethodPost, path+"/decision", request, &answer)
	var refused bool
	switch shim.ErrorCode(err) {
	case "gate_decided", "gate_closed":
		refused = true
		err = server.Do(cmd.Context(), http.MethodGet, path, nil, &answer)
	case "not_found":
		return fmt.Errorf("no gate %s in the project %s. CONTINUA_PROJECT names another project", printable(id), printable(projectName(&server)))
	}
	if err != nil {
		return err
	}
	var gate contract.Gate
	if err := json.Unmarshal(answer, &gate); err != nil {
		return fmt.Errorf("read the gate: %w", err)
	}
	if asJSON {
		if err := printJSON(cmd.OutOrStdout(), answer); err != nil {
			return err
		}
	}
	if refused {
		fmt.Fprintf(cmd.ErrOrStderr(), "Nothing changed: %s\n", closedGate(&gate))
		return exitGateClosed
	}
	if !asJSON {
		fmt.Fprintf(cmd.OutOrStdout(), "Stored the decision %s for %s (run %s, step %d).\n",
			request.Verdict, gateTool(&gate), gate.RunId, gate.Seq)
	}
	return nil
}

// closedGate says why the gate takes no decision.
func closedGate(g *contract.Gate) string {
	d := g.Decision
	if d == nil {
		return fmt.Sprintf("the gate is %s, without a decision.", g.Status)
	}
	text := fmt.Sprintf("the gate has the decision %s already, by %s at %s.", d.Verdict, printable(d.DecidedBy), d.DecidedAt.Local().Format(time.DateTime))
	if d.Comment != nil {
		text += " Comment: " + printable(*d.Comment)
	}
	return text
}

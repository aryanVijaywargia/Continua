package antigravity

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

// The tokens of a conversation are those of its database, or those of its transcript, and never both.
func TestConvert_Tokens(t *testing.T) {
	t.Parallel()
	row := func(input int64) counts { return counts{"made-up-1", agentlog.Tokens{Input: input}} }
	answer := func(index int, input int64) step { return step{Index: index, Type: response, Input: input} }
	for name, test := range map[string]struct {
		steps []step
		used  usage
		want  []int64
	}{
		"a row for each":            {[]step{answer(1, 7), answer(2, 7)}, usage{[]counts{row(10), row(20)}, []int{1, 2}}, []int64{10, 20}},
		"a row without tokens":      {[]step{answer(1, 7), answer(2, 7)}, usage{[]counts{row(10), row(0)}, []int{1, 2}}, []int64{10, 7}},
		"no database":               {[]step{answer(1, 7), answer(2, 8)}, usage{}, []int64{7, 8}},
		"more rows, all counted":    {[]step{answer(1, 7), answer(2, 8)}, usage{[]counts{row(7), row(8), row(9)}, []int{1, 2}}, []int64{7, 8}},
		"more rows, some counted":   {[]step{answer(1, 7), answer(2, 0)}, usage{[]counts{row(7), row(8), row(9)}, []int{1, 2}}, []int64{0, 24}},
		"no answer in the database": {[]step{answer(1, 0)}, usage{[]counts{row(7)}, nil}, []int64{7}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out whole.Session
			convert(&out, test.steps, test.used)
			got := make([]int64, 0, len(out.Events))
			for _, event := range out.Events {
				got = append(got, event.Answer.Tokens.Input)
			}
			assert.Equal(t, test.want, got)
		})
	}
}

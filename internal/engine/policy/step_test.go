package policy

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDocumentsKeepsTheLastOnes(t *testing.T) {
	t.Parallel()
	text := func(n int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"version":1,"servers":{"server %d":{}}}`, n))
	}
	var k documents
	first, err := k.load(text(0))
	require.NoError(t, err)
	for n := 1; n < 2*keptDocuments; n++ {
		doc, err := k.load(text(n))
		require.NoError(t, err)
		assert.NotNil(t, doc.server(fmt.Sprintf("server %d", n)), "each text has its own document")
		again, err := k.load(text(0))
		require.NoError(t, err)
		assert.Same(t, first, again, "the document in use stays")
	}
	assert.Len(t, k.kept, keptDocuments)

	for range 2 {
		_, err = k.load(json.RawMessage(`[]`))
		require.Error(t, err)
	}
	assert.Len(t, k.kept, keptDocuments, "a text that is no policy is not kept")
}

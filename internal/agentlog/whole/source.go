package whole

import "github.com/continua-ai/continua/internal/agentlog"

// SourceOf says which session the history with this id belongs to: that of a subagent has the one that
// started it, however deep it is. parents has the id of the parent of each subagent.
func SourceOf(agent agentlog.Agent, id string, parents map[string]string) agentlog.Source {
	key := Key(agent, id)
	source := agentlog.Source{Agent: agent, SessionID: id, Key: key, MainKey: key}
	root, ok := parents[id]
	if !ok || root == id {
		return source
	}
	for range len(parents) { // A broken history can have a circle.
		parent, ok := parents[root]
		if !ok || parent == root {
			break
		}
		source.Parents = append(source.Parents, Key(agent, root))
		root = parent
	}
	source.SessionID, source.MainKey = root, Key(agent, root)
	source.Subagent = &agentlog.Subagent{ID: id}
	return source
}

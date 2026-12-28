package postgres

import "fmt"

type statements struct {
	ensureConversation string
	lockConversation   string
	closeConversation  string
	listConversations  string
	readReceipt        string
	appendTranscript   string
	readMessages       string
	readRange          string
	discardMessages    string
	readRevision       string
	updateSummary      string
	readTurn           string
	readActiveTurn     string
	insertTurn         string
	finishTurn         string
	discardTurns       string
}

func newStatements(schema sessionSchema) statements {
	return statements{
		ensureConversation: fmt.Sprintf("INSERT INTO %s (conversation_id, closed) VALUES ($1, false) ON CONFLICT (conversation_id) DO NOTHING", schema.conversations),
		lockConversation:   fmt.Sprintf("SELECT closed FROM %s WHERE conversation_id = $1 FOR UPDATE", schema.conversations),
		closeConversation:  fmt.Sprintf("UPDATE %s SET closed = true, covered = 0, summary = '' WHERE conversation_id = $1", schema.conversations),
		listConversations:  fmt.Sprintf("SELECT conversation_id FROM %s WHERE NOT closed", schema.conversations),
		readReceipt:        fmt.Sprintf("SELECT digest FROM %s WHERE conversation_id = $1 AND append_id = $2", schema.appends),
		appendTranscript:   fmt.Sprintf("INSERT INTO %[1]s (conversation_id, append_id, digest, messages, message_end) SELECT $1, $2, $3, $4::text, COALESCE(MAX(message_end), 0) + $5 FROM %[1]s WHERE conversation_id = $1 RETURNING message_end", schema.appends),
		readMessages:       fmt.Sprintf("SELECT a.message_end, a.messages, 0::bigint AS range_start FROM %s AS a JOIN %s AS c USING (conversation_id) WHERE a.conversation_id = $1 AND NOT c.closed ORDER BY a.message_end", schema.appends, schema.conversations),
		readRange: fmt.Sprintf(`SELECT message_end, messages,
			(SELECT COALESCE(MAX(message_end), 0) FROM %[1]s WHERE conversation_id = $1 AND message_end <= $2) AS range_start
		FROM %[1]s WHERE conversation_id = $1 AND message_end > $2 AND message_end <=
			(SELECT MIN(message_end) FROM %[1]s WHERE conversation_id = $1 AND message_end >= $3)
		ORDER BY message_end`, schema.appends),
		discardMessages: fmt.Sprintf("UPDATE %s SET messages = NULL WHERE conversation_id = $1", schema.appends),
		readRevision:    fmt.Sprintf("SELECT closed, covered, summary, COALESCE((SELECT MAX(message_end) FROM %s WHERE conversation_id = $1), 0) FROM %s WHERE conversation_id = $1", schema.appends, schema.conversations),
		updateSummary:   fmt.Sprintf("UPDATE %s SET covered = $2, summary = $3 WHERE conversation_id = $1", schema.conversations),
		readTurn: fmt.Sprintf(`SELECT t.intent, COALESCE(t.history_head, 0), t.history_covered, t.history_summary, a.digest
		FROM %s AS t LEFT JOIN %s AS a ON a.conversation_id = t.conversation_id AND a.message_end = t.completion_end
		WHERE t.conversation_id = $1 AND t.turn_id = $2`, schema.turns, schema.appends),
		readActiveTurn: fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s WHERE conversation_id = $1 AND completion_end IS NULL)", schema.turns),
		insertTurn:     fmt.Sprintf("INSERT INTO %s (conversation_id, turn_id, intent, history_head, history_covered, history_summary) VALUES ($1, $2, $3::text, NULLIF($4::bigint, 0), $5, $6)", schema.turns),
		finishTurn:     fmt.Sprintf("UPDATE %s SET completion_end = $3 WHERE conversation_id = $1 AND turn_id = $2 AND completion_end IS NULL", schema.turns),
		discardTurns:   fmt.Sprintf("DELETE FROM %s WHERE conversation_id = $1", schema.turns),
	}
}

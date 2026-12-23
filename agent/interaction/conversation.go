package interaction

import "github.com/Tangerg/scope/core/chat"

type conversation struct{ entries []conversationEntry }

type conversationEntry struct {
	message chat.Message
	round   *RoundResults
}

func (c *conversation) add(messages ...chat.Message) {
	for _, message := range messages {
		c.entries = append(c.entries, conversationEntry{message: message})
	}
}

func (c *conversation) addRound(round *RoundResults) {
	c.entries = append(c.entries, conversationEntry{round: round})
}

func (c *conversation) messages() []chat.Message {
	if c == nil {
		return nil
	}
	messages := make([]chat.Message, len(c.entries))
	for index, entry := range c.entries {
		if entry.round != nil {
			entry.message = entry.round.toolMessage()
		}
		messages[index] = entry.message.Clone()
	}
	return messages
}

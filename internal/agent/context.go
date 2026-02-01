package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/didasy/tldr"
)

// ContextManager handles token counting and message truncation.
type ContextManager struct {
	maxTokens       int             // Maximum context size (num_ctx)
	targetRatio     float64         // Target usage ratio (e.g., 0.8 = keep 80% headroom for response)
	charsPerToken   float64         // Estimated characters per token
	reserveForReply int             // Tokens to reserve for model's reply
	toolSummarizer  *ToolSummarizer // Summarizes tool outputs
}

// NewContextManager creates a context manager.
func NewContextManager(maxTokens int) *ContextManager {
	return &ContextManager{
		maxTokens:       maxTokens,
		targetRatio:     0.75,              // Use 75% for prompt, leave 25% for response
		charsPerToken:   3.5,               // Conservative estimate (English text ~4, code ~3)
		reserveForReply: 2048,              // Reserve tokens for model response
		toolSummarizer:  NewToolSummarizer(), // For compressing tool outputs
	}
}

// EstimateTokens estimates the token count for a string.
func (cm *ContextManager) EstimateTokens(text string) int {
	return int(float64(len(text)) / cm.charsPerToken)
}

// EstimateMessageTokens estimates tokens for a message including role overhead.
func (cm *ContextManager) EstimateMessageTokens(msg Message) int {
	// Base overhead for message structure (role, formatting)
	tokens := 4

	// Content
	tokens += cm.EstimateTokens(msg.Content)

	// Tool calls
	for _, tc := range msg.ToolCalls {
		tokens += 10 // Overhead for tool call structure
		tokens += cm.EstimateTokens(tc.Name)
		tokens += cm.EstimateTokens(string(tc.Args))
	}

	// Tool result metadata
	if msg.ToolCallID != "" {
		tokens += 5
		tokens += cm.EstimateTokens(msg.ToolCallID)
	}

	return tokens
}

// EstimateToolTokens estimates tokens for tool definitions.
func (cm *ContextManager) EstimateToolTokens(tools []Tool) int {
	tokens := 0
	for _, tool := range tools {
		tokens += 10 // Overhead for tool structure
		tokens += cm.EstimateTokens(tool.Name)
		tokens += cm.EstimateTokens(tool.Description)
		tokens += cm.EstimateTokens(string(tool.Parameters))
	}
	return tokens
}

// TotalTokens estimates total tokens for a request.
func (cm *ContextManager) TotalTokens(messages []Message, tools []Tool) int {
	total := cm.EstimateToolTokens(tools)
	for _, msg := range messages {
		total += cm.EstimateMessageTokens(msg)
	}
	return total
}

// TruncateResult contains information about what was truncated.
type TruncateResult struct {
	Original       int    // Original message count
	Kept           int    // Messages kept
	Removed        int    // Messages removed
	TokensBefore   int    // Estimated tokens before
	TokensAfter    int    // Estimated tokens after
	WasTruncated   bool   // Whether truncation occurred
	AddedSummary   bool   // Whether a summary was injected
	Summary        string // The generated summary (if any)
}

// TruncateMessages truncates messages to fit within context limit.
// Keeps: system prompt (first message if system), recent messages, and ensures
// tool call/result pairs stay together.
func (cm *ContextManager) TruncateMessages(messages []Message, tools []Tool) ([]Message, TruncateResult) {
	result := TruncateResult{
		Original: len(messages),
	}

	if len(messages) == 0 {
		result.Kept = 0
		return messages, result
	}

	toolTokens := cm.EstimateToolTokens(tools)
	maxPromptTokens := int(float64(cm.maxTokens)*cm.targetRatio) - cm.reserveForReply

	result.TokensBefore = cm.TotalTokens(messages, tools)

	// If we're under the limit, no truncation needed
	if result.TokensBefore <= maxPromptTokens {
		result.Kept = len(messages)
		result.TokensAfter = result.TokensBefore
		return messages, result
	}

	result.WasTruncated = true

	// Separate system message if present
	var systemMsg *Message
	workingMessages := messages
	if len(messages) > 0 && messages[0].Role == RoleSystem {
		systemMsg = &messages[0]
		workingMessages = messages[1:]
	}

	// Calculate tokens for system message and tools
	fixedTokens := toolTokens
	if systemMsg != nil {
		fixedTokens += cm.EstimateMessageTokens(*systemMsg)
	}

	availableTokens := maxPromptTokens - fixedTokens

	// Keep messages from the end (most recent), respecting tool call pairs
	var kept []Message
	keptTokens := 0

	// Work backwards through messages
	for i := len(workingMessages) - 1; i >= 0; i-- {
		msg := workingMessages[i]
		msgTokens := cm.EstimateMessageTokens(msg)

		// Check if this is a tool result - if so, we need to keep the assistant message with tool calls
		if msg.Role == RoleTool && i > 0 {
			// Find the corresponding assistant message with tool calls
			// It should be before this tool result
			assistantIdx := -1
			for j := i - 1; j >= 0; j-- {
				if workingMessages[j].Role == RoleAssistant && len(workingMessages[j].ToolCalls) > 0 {
					assistantIdx = j
					break
				}
				if workingMessages[j].Role == RoleUser {
					break // Don't look past user messages
				}
			}

			if assistantIdx >= 0 {
				// Calculate tokens for the entire tool call chain (assistant + all tool results)
				chainTokens := 0
				chainMessages := []Message{}

				for k := assistantIdx; k <= i; k++ {
					chainTokens += cm.EstimateMessageTokens(workingMessages[k])
					chainMessages = append(chainMessages, workingMessages[k])
				}

				if keptTokens+chainTokens <= availableTokens {
					// Prepend the chain
					kept = append(chainMessages, kept...)
					keptTokens += chainTokens
					i = assistantIdx // Skip past the messages we just added
					continue
				} else {
					// Can't fit this chain, stop here
					break
				}
			}
		}

		// Regular message
		if keptTokens+msgTokens <= availableTokens {
			kept = append([]Message{msg}, kept...)
			keptTokens += msgTokens
		} else {
			break
		}
	}

	// Build final message list
	var finalMessages []Message
	if systemMsg != nil {
		finalMessages = append(finalMessages, *systemMsg)
	}

	// If we truncated, summarize the removed messages
	if len(kept) < len(workingMessages) {
		removedMessages := workingMessages[:len(workingMessages)-len(kept)]
		result.Removed = len(removedMessages)

		// Generate summary of removed conversation
		summary := cm.SummarizeMessages(removedMessages)
		result.Summary = summary
		result.AddedSummary = true

		// Add summary as context
		contextNotice := Message{
			Role:    RoleUser,
			Content: fmt.Sprintf("[Earlier conversation summary: %s]\n\nContinue from here.", summary),
		}
		finalMessages = append(finalMessages, contextNotice)
	}

	finalMessages = append(finalMessages, kept...)

	result.Kept = len(finalMessages)
	result.TokensAfter = cm.TotalTokens(finalMessages, tools)

	return finalMessages, result
}

// SummarizeMessages uses TLDR to summarize a list of messages.
func (cm *ContextManager) SummarizeMessages(messages []Message) string {
	// Convert messages to prose text
	var textParts []string
	for _, msg := range messages {
		if msg.Content == "" {
			continue
		}
		switch msg.Role {
		case RoleUser:
			textParts = append(textParts, "User asked: "+msg.Content)
		case RoleAssistant:
			textParts = append(textParts, "Assistant responded: "+msg.Content)
		case RoleTool:
			// Skip tool results for summarization - they're often not prose
			continue
		}
	}

	if len(textParts) == 0 {
		return "Earlier conversation about tool usage."
	}

	text := strings.Join(textParts, " ")

	// Use TLDR to extract key sentences
	bag := tldr.New()
	sentences, err := bag.Summarize(text, 3) // Get top 3 sentences
	if err != nil || len(sentences) == 0 {
		// Fallback: just take first 200 chars
		if len(text) > 200 {
			return text[:200] + "..."
		}
		return text
	}

	// Clean up and join sentences
	var cleaned []string
	for _, s := range sentences {
		s = strings.TrimSpace(s)
		if s != "" {
			cleaned = append(cleaned, s)
		}
	}

	return strings.Join(cleaned, " ")
}

// CompressToolResult compresses a tool result using smart summarization or truncation.
// toolName is used to detect the type of output for better summarization.
func (cm *ContextManager) CompressToolResult(result string, maxTokens int) string {
	return cm.CompressToolResultWithName("", result, maxTokens)
}

// CompressToolResultWithName compresses a tool result, using the tool name for smarter extraction.
func (cm *ContextManager) CompressToolResultWithName(toolName, result string, maxTokens int) string {
	tokens := cm.EstimateTokens(result)
	if tokens <= maxTokens {
		return result
	}

	// Try smart summarization first
	if cm.toolSummarizer != nil {
		if summary, ok := cm.toolSummarizer.Summarize(toolName, result); ok {
			// Check if summary fits
			if cm.EstimateTokens(summary) <= maxTokens {
				return "[Summarized] " + summary
			}
		}
	}

	// Fall back to truncation
	maxChars := int(float64(maxTokens) * cm.charsPerToken)
	if len(result) <= maxChars {
		return result
	}

	// Keep beginning and end, truncate middle
	keepChars := maxChars - 50 // Leave room for truncation message
	if keepChars < 100 {
		return result[:maxChars-20] + "\n[...truncated...]"
	}

	half := keepChars / 2
	return result[:half] + "\n[..." + formatTokenCount(tokens-maxTokens) + " truncated...]\n" + result[len(result)-half:]
}

func formatTokenCount(tokens int) string {
	if tokens > 1000 {
		return json.Number(string(rune(tokens/1000))).String() + "k+ tokens"
	}
	return "content"
}

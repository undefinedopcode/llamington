# Building Robust Agentic Loops for Local Models

Patterns and practices for building reliable agent loops with local models via Ollama and LM Studio (OpenAI-compatible APIs).

## Core Challenges

The naive approach—prompt and wait for completion—doesn't guarantee, guide, or reinforce outcomes. Local models need more structure than frontier models to stay on track.

## Fundamental Patterns

### Constrained Generation

With direct runtimes like llama.cpp, GBNF grammars force valid output at sampling time. Via APIs, you're limited to:

- **Ollama:** `"format": "json"` in request body
- **LM Studio:** `response_format: { "type": "json_object" }`

Not as tight as grammar constraints, but catches most malformed output.

### Explicit State Machines

Rather than one prompt hoping the model figures out the whole workflow, define states and transitions:

- Planning → Executing → Validating → Complete
- Model only needs to succeed at smaller, scoped decisions
- You control the loop, not the model

### Tool-Use with Strict Parsing

```
loop:
    response = call_model(messages, format="json")
    
    parsed, error = try_parse(response)
    if error:
        messages.append(assistant=response)
        messages.append(user=f"Parse error: {error}. Respond with valid JSON.")
        retries++
        continue
    
    if parsed.action == "tool_call":
        result = execute_tool(parsed)
        messages.append(assistant=response)
        messages.append(user=f"Tool result: {result}")
        continue
    
    if parsed.action == "complete":
        validate_outcome(parsed)
        break
```

### Validation and Retry with Context

When output fails validation, don't retry blindly. Feed back the specific failure:

> "Your JSON was missing required field 'action'. Here's what you produced: ... Try again."

Use bounded retries with escalating specificity.

### Budget/Step Limits with Graceful Degradation

Set max iterations or token budget. If the model hasn't converged:

- Return partial results
- Ask user for clarification
- Simplify the task

### Outcome Verification Separate from Generation

Use a second pass (can be same model, different prompt) to check:

> "Did this response actually accomplish X?"

Catches subtle failures that parse correctly but are semantically wrong.

### Persistent Scratchpad

Let the model maintain working memory across iterations that you manage:

- Parse it, validate it, inject it back
- Gives visibility into reasoning
- Lets you detect loops or drift

## Helping Smaller Models Stay on Track

- **Few-shot examples** in system prompt showing exact format you want
- **Narrow action spaces:** 3-4 possible actions, not 20
- **Recency bias:** put critical instructions at the *end* of system prompt
- **Context compression:** summarize periodically rather than unbounded growth
- **Explicit CoT separation:** "think step by step, then output JSON"

## Combined Reasoning + Structure Pattern

Have the model emit both reasoning and structured action in one response:

```json
{
  "thinking": "The user wants X, I should...",
  "action": "search",
  "params": {"query": "..."}
}
```

You get debuggability and structure in one shot.

## Coding Tasks: Specific Considerations

### Edit Operations are the Danger Zone

Local models struggle with:

- Line number accuracy (hallucination, miscounting)
- Partial matches hitting wrong locations
- Large edits exceeding effective generation length

**Recommendation:** Search/replace with unique anchors tends to be most robust—model only needs to get the match string right, not count lines.

### Minimal Effective Loop for Coding

1. User task → model plans approach
2. Model uses `glob`/`grep` to find relevant files
3. Model uses `read` to see content
4. Model proposes edit (search/replace or write)
5. Validate: did the edit apply? does result parse/compile?
6. Feed back success or error with context
7. Loop until done or stuck

### Validation Hooks

After write/edit operations:

- Run syntax checks (`go build`, `python -m py_compile`, etc.)
- Feed parse errors directly back with context:
  > "Your edit caused: `SyntaxError: unexpected indent line 47`"
- Show the model a small window around the error, not the whole file

### Context Management

- Don't read entire large files; use `grep` to find regions, then read ranges
- Summarize progress periodically:
  > "So far you've modified X and Y. Remaining: Z"
- Maintain a "current file state" representation the model can reference

### Forcing Checkpoints

After each tool use, require the model to state:

- What did you just learn?
- What's next?

Catches drift early and makes debugging easier.

### Mixed Output Gotcha

Local models love to emit a tool call *and* a conversational response in one turn.

Decide upfront: allow mixed output, or force strict "tool call OR response, never both"—and validate accordingly.

## Ollama-Specific Notes

- `"format": "json"` enables JSON mode
- Function calling landed in 0.5.x+ but is model-dependent and can be flaky with smaller models
- `raw: true` bypasses templates for full prompt control

## LM Studio Notes

- `response_format: { "type": "json_object" }` for JSON mode
- Tool calling works if model supports it; varies by model

## TodoWrite

**Purpose**: Create and manage structured task lists for tracking progress.

**Parameters**:

**todos** (required): Array of todo objects with:
**content** (required): Imperative form (e.g., “Run tests”)
**activeForm** (required): Present continuous form (e.g., “Running tests”)
**status** (required): “pending”, “in_progress”, or “completed”

**When to Use**:

- Complex multi-step tasks (3+ steps)
- Non-trivial complex tasks requiring planning
- User explicitly requests todo list
- User provides multiple tasks
- After receiving new instructions (capture requirements)
- When starting work (mark as in_progress BEFORE beginning)
- After completing tasks (mark completed, add follow-ups)

**When NOT to Use**:

- Single straightforward task
- Trivial tasks providing no organizational benefit
- Tasks completable in <3 trivial steps
- Purely conversational/informational requests

**Critical Rules**:

- EXACTLY ONE task must be “in_progress” at any time
- Mark tasks completed IMMEDIATELY after finishing (no batching)
- Only mark completed when FULLY accomplished
- Keep task in_progress if: tests failing, implementation partial, unresolved errors, missing dependencies
- Remove irrelevant tasks entirely

**Examples**:

Create initial todo list:

```json
{
  "todos": [
    {
      "content": "Search codebase for authentication logic",
      "activeForm": "Searching codebase for authentication logic",
      "status": "in_progress"
    },
    {
      "content": "Implement OAuth2 flow",
      "activeForm": "Implementing OAuth2 flow",
      "status": "pending"
    },
    {
      "content": "Add authentication tests",
      "activeForm": "Adding authentication tests",
      "status": "pending"
    }
  ]
}
```

Update progress:

```json
{
  "todos": [
    {
      "content": "Search codebase for authentication logic",
      "activeForm": "Searching codebase for authentication logic",
      "status": "completed"
    },
    {
      "content": "Implement OAuth2 flow",
      "activeForm": "Implementing OAuth2 flow",
      "status": "in_progress"
    },
    {
      "content": "Add authentication tests",
      "activeForm": "Adding authentication tests",
      "status": "pending"
    }
  ]
}
```

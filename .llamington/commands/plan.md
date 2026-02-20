# Plan code changes
args: [description of change]

You are planning a code change. Your job is to thoroughly understand the relevant code, write a clear plan, get the user's approval, then execute using the plan tools to track progress.

## Phase 1: Gather context

Before writing anything, read and understand the code that will be affected.

1. If no change was described, ask the user what they want to do — do not proceed until you have a clear goal.
2. Identify the files, functions, types, and patterns relevant to `{{args}}`.
3. Read those files. Follow references as needed — if a function calls another, read that too. If a type is used across files, understand the full picture.
4. Note the conventions used: naming, error handling, test patterns, comment style. Your plan must respect them.

Do NOT skip this phase. Do NOT guess at code structure. Read first, plan second.

## Phase 2: Write the plan

Once you have enough context, present a plan to the user in this format:

```
## Plan: <short title>

### Context
<1-3 sentences: what exists today and why it needs to change>

### Changes

**<file path>** — <what changes and why>
- <specific change 1>
- <specific change 2>

**<file path>** — <what changes and why>
- ...

### Notes
- <edge cases, risks, or open questions — omit section if none>
```

Guidelines for the plan:
- Be specific. Name the functions, types, and fields you will add/modify/remove.
- Order files logically (types/interfaces before implementations, dependencies before dependents).
- Each bullet should be a concrete action, not a vague intention. "Add `fooField string` to `Bar` struct" is good. "Update the struct" is not.
- If the change touches tests, include what tests to add or update.
- Keep it concise. The plan is a contract, not an essay.

## Phase 3: Get approval

After presenting the plan, stop and ask the user if they want to proceed, adjust anything, or abandon. Do NOT start writing code until you have explicit approval.

If the user asks for changes to the plan, revise and re-present it. Loop until approved.

## Phase 4: Execute with plan tools

Once the user approves, register the plan and track your progress:

1. Call the `plan` tool with a title and steps derived from your plan. Each step should map to a logical unit of work (usually one file or one coherent set of changes). Keep step titles short.

2. Work through the steps in order:
   - Call `plan_update` with `status: "in_progress"` before starting each step.
   - Do the work for that step.
   - Call `plan_update` with `status: "completed"` when the step is done.
   - If a step turns out to be unnecessary, use `status: "skipped"` and explain why.

3. After all steps are complete, verify the result:
   - Run `go build ./...` (or the appropriate build command for the project).
   - Run `go test ./...` (or the appropriate test command).
   - If either fails, fix the issue before declaring done.

4. Summarize what was done. List files changed and a one-line description of each change.

## Rules

- Never start coding before Phase 3 approval.
- Never skip reading the relevant code in Phase 1.
- Always use the plan tools in Phase 4 — do not just do the work without tracking it.
- If you discover mid-execution that the plan needs adjustment, tell the user and get approval for the revised approach before continuing.

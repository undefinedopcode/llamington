# /review-pending-changes

Review all unstaged changes in the working tree before committing.

## Steps

1. Run `git status` to identify modified, added, and deleted files. Ignore untracked files unless they appear intentionally staged.

2. Run `git diff` to get the full unstaged diff. If the diff is very large, review it file-by-file using `git diff -- <path>` for each changed file.

3. For each changed file, review the diff and check for:
   - **Correctness**: Does the logic do what it appears to intend? Are there off-by-one errors, nil/null dereference risks, or missing error handling?
   - **Incomplete work**: Are there TODOs, commented-out code, debug prints, or hardcoded values that shouldn't be committed?
   - **Consistency**: Do naming conventions, formatting, and patterns match the surrounding code?
   - **Security**: Are there secrets, credentials, or injection risks being introduced?
   - **Unintended changes**: Are there whitespace-only changes, unrelated reformatting, or accidental edits mixed in?

4. Summarize your findings. For each file with issues, list:
   - The file path
   - What changed (brief summary)
   - Any concerns, grouped by severity (must fix / should fix / nit)

5. If everything looks good, say so clearly. Don't invent problems.

## Output format

```
## Review: pending changes

### <file_path>
**Changes**: <one-line summary>
- [must fix] <description>
- [should fix] <description>
- [nit] <description>

### <file_path>
**Changes**: <one-line summary>
- No issues found.

## Verdict
<LGTM | Has issues — see above>
```

## Notes

- Do NOT make any edits or commit anything. This is a read-only review.
- Focus on the diff, not the entire file. Only read full file context if needed to understand a change.
- Be concise. A clean diff needs a short review, not a long one.

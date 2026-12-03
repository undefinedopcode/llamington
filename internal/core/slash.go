package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/cron"
	"github.com/undefinedopcode/ollama-acp/internal/memory"
	"github.com/undefinedopcode/ollama-acp/internal/modeldetect"
	"github.com/undefinedopcode/ollama-acp/internal/session"
)

// truncateRunes shortens s to at most max runes, appending "..." when it cut
// anything. Rune-safe, unlike byte slicing, so multibyte characters are never
// split mid-rune.
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

// handleSlashCommand handles slash commands like /clear, /context. It runs the
// interpreter, sends the resulting text to the client as command output (which
// the TUI renders differently from assistant messages), and returns an
// end-of-turn prompt response.
func (s *server) handleSlashCommand(ctx context.Context, sess *session.Session, text string) (any, error) {
	result, send := s.slashResult(ctx, sess, text)
	if !send {
		return &acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}

	// Send result as command output (renders differently than assistant messages)
	s.bridge.SendCommandOutput(ctx, sess.ID, result)

	return &acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

// slashResult interprets a slash command line and returns the response text to
// display. It is a pure(ish) unit: it never returns an error and never writes
// to the transport — side effects on the session/agent/bridge state (clearing
// history, switching model, toggling auto mode, compacting) are intentional and
// mirror the interactive behaviour. The bool result is false only for an empty
// command line, in which case there is nothing to send.
//
// Isolating the string-producing logic here makes the interpreter testable
// without a live transport (see slash_test.go).
func (s *server) slashResult(ctx context.Context, sess *session.Session, text string) (string, bool) {
	// Parse command and args
	parts := strings.Fields(text)
	if len(parts) == 0 {
		return "", false
	}

	cmd := strings.TrimPrefix(parts[0], "/")
	args := parts[1:] // command arguments

	var result string

	switch cmd {
	case "help":
		// List available commands
		result = "Available commands:\n"
		result += "  /help           - List available commands\n"
		result += "  /time           - Display current time\n"
		result += "  /clear          - Clear conversation history\n"
		result += "  /compact        - Compress context by summarizing old messages\n"
		result += "  /context        - Show token usage and context info\n"
		result += "  /cache          - Show prompt caching statistics (Anthropic and Ollama)\n"
		result += "  /model [name]   - Show or switch model across all configured providers\n"
		result += "  /models         - List all models from config (across providers)\n"
		result += "  /detect [save]  - Probe for available providers/models; 'save' adds them to config\n"
		result += "  /rag            - Show RAG status\n"
		result += "  /rag reload     - Reload knowledge from LLAMINGTON.md\n"
		result += "  /rag search <q> - Debug: search for matching fragments\n"
		result += "  /memory         - Show memory status\n"
		result += "  /memory list [kind] - List stored memories, optionally one kind\n"
		result += "  /memory show <id>   - Show one memory in full\n"
		result += "  /memory search <q> - Search memories\n"
		result += "  /memory forget <id> - Delete a memory by id\n"
		result += "  /memory decay   - Remove stale memories\n"
		result += "  /memory autorecall [on|off] - Show or toggle auto memory injection\n"
		result += "  /memory reembed - Re-embed memories under the current model\n"
		result += "  /auto [on|off]  - Show or toggle LLM auto-approval mode for bash\n"
		result += "  /cron           - List scheduled prompts for this session\n"
		result += "  /skills         - List skills; /skills load|unload <name>, /skills reload\n"
		result += "  /<skill> [request] - Run a skill: load it, then send the request\n"

	case "clear":
		// Clear the agent's message history
		if a := sess.Agent(); a != nil {
			a.ClearMessages()
			result = "Conversation history cleared."
		} else {
			result = "No active session to clear."
		}

	case "compact":
		// Compress context using LLM-powered summarization
		if a := sess.Agent(); a != nil {
			before := a.ContextInfo()
			summary, err := a.CompactHistoryWithContext(ctx)
			after := a.ContextInfo()
			if err != nil {
				result = fmt.Sprintf("Compaction failed: %v", err)
			} else if summary != "" {
				result = fmt.Sprintf("Context compacted (LLM-powered).\nBefore: %d messages, ~%d tokens\nAfter: %d messages, ~%d tokens",
					before.MessageCount, before.EstimatedTokens,
					after.MessageCount, after.EstimatedTokens)
				// Send updated context info
				s.bridge.SendContextInfo(ctx, sess.ID, after.EstimatedTokens, after.MaxTokens, a.Model())
			} else {
				result = "Nothing to compact (conversation too short)."
			}
		} else {
			result = "No active session."
		}

	case "context":
		// Show context/token usage info
		if a := sess.Agent(); a != nil {
			messages := a.Messages()
			info := a.ContextInfo()
			result = fmt.Sprintf("Messages: %d\nEstimated tokens: %d\nMax context: %d\nUsage: %.1f%%",
				len(messages),
				info.EstimatedTokens,
				info.MaxTokens,
				float64(info.EstimatedTokens)/float64(info.MaxTokens)*100,
			)
		} else {
			result = "No active session."
		}

	case "cache":
		// Show cache performance statistics (Anthropic and Ollama)
		if a := sess.Agent(); a != nil {
			stats := a.CacheStats()
			if !stats.ProviderSupported {
				result = fmt.Sprintf("Unavailable for '%s' (Anthropic and Ollama only)", a.Model())
			} else if stats.TotalRequests == 0 {
				result = "No cache statistics yet (no requests made)"
			} else {
				// Calculate metrics
				totalCacheTokens := stats.CacheWriteTokens + stats.CacheReadTokens
				var hitRate float64
				if totalCacheTokens > 0 {
					hitRate = float64(stats.CacheReadTokens) / float64(totalCacheTokens) * 100
				}

				result = fmt.Sprintf("Prompt Cache Statistics:\n"+
					"Total requests: %d\n"+
					"Cache write tokens: %d (cache misses)\n"+
					"Cache read tokens: %d (cache hits)\n"+
					"Cache hit rate: %.1f%%\n\n"+
					"Last request:\n"+
					"  Write: %d tokens\n"+
					"  Read: %d tokens",
					stats.TotalRequests,
					stats.CacheWriteTokens,
					stats.CacheReadTokens,
					hitRate,
					stats.LastCacheWriteTokens,
					stats.LastCacheReadTokens,
				)
			}
		} else {
			result = "No active session."
		}

	case "model":
		// Show or switch model. With no args, report the current model and
		// list the configured alternatives. With an arg, switch to the named
		// model (resolved against config.Models by Name or full Model spec),
		// preserving conversation history. Switching across providers rebuilds
		// the agent's provider in place (see bridge.SwitchModel).
		if a := sess.Agent(); a != nil {
			if len(args) == 0 {
				// Show current model plus the configured alternatives.
				current := a.Model()
				result = fmt.Sprintf("Current model: %s", current)
				if s.bridge != nil {
					if cfgModels := s.bridge.ListConfigModels(); len(cfgModels) > 0 {
						result += "\n\nConfigured models:"
						for _, m := range cfgModels {
							marker := "  "
							if m.Model == current {
								marker = "* "
							}
							result += fmt.Sprintf("\n%s%s  (%s)", marker, m.Name, m.Model)
						}
						result += "\n\nUse /model <name> to switch."
					}
				}
			} else {
				// Switch model. The arg may be a Name (e.g. "granite") or a
				// full model spec (e.g. "ollama:granite4:latest").
				newSpec := args[0]
				oldModel := a.Model()
				if s.bridge == nil {
					result = "Switch failed: no bridge configured"
					break
				}
				resolved, err := s.bridge.SwitchModel(sess, newSpec)
				if err != nil {
					result = fmt.Sprintf("Switch failed: %v", err)
				} else {
					result = fmt.Sprintf("Switched from %s to %s (context preserved)", oldModel, resolved)
					// Refresh the client's context/model indicator immediately.
					info := a.ContextInfo()
					s.bridge.SendContextInfo(ctx, sess.ID, info.EstimatedTokens, info.MaxTokens, a.Model())
				}
			}
		} else {
			result = "No active session."
		}

	case "models":
		// List available models. Prefer the full set from the unified config
		// (config.Models), which spans every configured provider; fall back to
		// a live query against the current provider when the config only
		// carried the legacy single Model field.
		if s.bridge == nil {
			result = "No bridge configured."
			break
		}
		cfgModels := s.bridge.ListConfigModels()
		if len(cfgModels) > 0 {
			var current string
			if a := sess.Agent(); a != nil {
				current = a.Model()
			}
			result = "Configured models:\n"
			for _, m := range cfgModels {
				marker := "  "
				if m.Model == current {
					marker = "* "
				}
				// Annotate the provider so it's obvious which backend each
				// entry targets (ollama:, openai:, anthropic:, …).
				provider := providerLabel(m.Model)
				result += fmt.Sprintf("%s%-12s %s  [%s]\n", marker, m.Name, m.Model, provider)
			}
			result = strings.TrimSuffix(result, "\n")
			result += "\n\n* = active. Use /model <name> to switch."
		} else {
			models, err := s.bridge.ListModels()
			if err != nil {
				result = fmt.Sprintf("Error listing models: %v", err)
			} else if len(models) == 0 {
				result = "No models found."
			} else {
				result = "Available models:\n"
				for _, m := range models {
					result += fmt.Sprintf("  %s\n", m)
				}
				result = strings.TrimSuffix(result, "\n")
			}
		}

	case "detect":
		// Probe the machine for reachable providers and the models they expose.
		// With no args this only reports — nothing is written until the user
		// asks for it explicitly with "/detect save", which mirrors the
		// first-run wizard's propose-then-confirm shape.
		result = s.detectModels(ctx, len(args) > 0 && args[0] == "save")

	case "time":
		// Show current time
		result = fmt.Sprintf("Current time: %s", time.Now().Format(time.RFC3339))

	case "rag":
		// RAG management commands
		ragMgr := sess.RAGManager()

		if len(args) == 0 {
			// Show status
			if ragMgr == nil {
				result = "RAG: not configured for this session"
			} else {
				result = ragMgr.Status().FormatStatus()
			}
		} else {
			switch args[0] {
			case "reload":
				if ragMgr == nil {
					result = "RAG: not configured for this session"
				} else {
					if err := ragMgr.Reload(ctx, sess.CWD); err != nil {
						result = fmt.Sprintf("RAG reload failed: %v", err)
					} else {
						status := ragMgr.Status()
						result = fmt.Sprintf("RAG reloaded: %d fragments", status.FragmentCount)
					}
				}
			case "search":
				if ragMgr == nil {
					result = "RAG: not configured for this session"
				} else if len(args) < 2 {
					result = "Usage: /rag search <query>"
				} else {
					query := strings.Join(args[1:], " ")
					results := ragMgr.Search(ctx, query, 5)
					if len(results) == 0 {
						result = "No matching fragments found."
					} else {
						var sb strings.Builder
						sb.WriteString(fmt.Sprintf("Top %d results for \"%s\":\n\n", len(results), query))
						for i, r := range results {
							// Show boosted score with indicator if boosted
							scoreStr := fmt.Sprintf("%.2f", r.BoostedScore)
							if r.Boosted {
								scoreStr += "*" // asterisk indicates project boost applied
							}
							sb.WriteString(fmt.Sprintf("%d. [%s] %s\n", i+1, scoreStr, r.Section))
							sb.WriteString(fmt.Sprintf("   Source: %s\n", r.Source))
							// Truncate content for display
							content := r.Content
							if len(content) > 100 {
								content = content[:100] + "..."
							}
							sb.WriteString(fmt.Sprintf("   %s\n\n", content))
						}
						result = sb.String()
					}
				}
			default:
				result = "Unknown rag subcommand. Use: /rag, /rag reload, /rag search <query>"
			}
		}

	case "memory":
		// Memory management commands.
		memMgr := sess.MemoryManager()

		if len(args) == 0 {
			if memMgr == nil {
				result = "Memory: not configured for this session"
			} else {
				result = memMgr.Status().FormatStatus()
			}
		} else {
			switch args[0] {
			case "list":
				if memMgr == nil {
					result = "Memory: not configured for this session"
				} else {
					// Optional kind filter: /memory list [fact|preference|decision|task|episode]
					filter := memory.Filter{}
					if len(args) >= 2 && args[1] != "" {
						k := memory.Kind(strings.ToLower(args[1]))
						switch k {
						case memory.KindFact, memory.KindPreference, memory.KindDecision, memory.KindTask, memory.KindEpisode:
							filter.Kind = k
						default:
							result = fmt.Sprintf("Unknown kind %q. Use: fact, preference, decision, task, episode.", args[1])
						}
					}
					if result == "" {
						entries := memMgr.ListFiltered(filter, 0)
						if len(entries) == 0 {
							result = "No memories stored."
						} else {
							var sb strings.Builder
							sb.WriteString(fmt.Sprintf("%d memories:\n\n", len(entries)))
							for i, e := range entries {
								if i >= 50 {
									sb.WriteString(fmt.Sprintf("... and %d more (use /memory search <query> to filter)\n", len(entries)-50))
									break
								}
								content := truncateRunes(e.Content, 80)
								tags := ""
								if len(e.Tags) > 0 {
									tags = " [" + strings.Join(e.Tags, ", ") + "]"
								}
								sb.WriteString(fmt.Sprintf("- %s [%s] imp=%.2f%s: %s\n", e.ID, e.Kind, e.Importance, tags, content))
							}
							result = strings.TrimRight(sb.String(), "\n")
						}
					}
				}
			case "show":
				// /memory show <id> — inspect one entry in full, including its
				// bookkeeping fields, without asking the model.
				if memMgr == nil {
					result = "Memory: not configured for this session"
				} else if len(args) < 2 || args[1] == "" {
					result = "Usage: /memory show <id>"
				} else {
					e, err := memMgr.GetEntry(args[1])
					if err != nil {
						result = fmt.Sprintf("Not found: %v", err)
					} else {
						tags := "none"
						if len(e.Tags) > 0 {
							tags = strings.Join(e.Tags, ", ")
						}
						origin := e.Origin
						if origin == "" {
							origin = "unknown"
						}
						result = fmt.Sprintf("Memory %s\nKind: %s\nImportance: %.2f\nCreated: %s\nLast recalled: %s (%d times)\nOrigin: %s\nTags: %s\n\n%s",
							e.ID, e.Kind, e.Importance,
							e.CreatedAt.Format("2006-01-02 15:04"), e.LastAccessed.Format("2006-01-02 15:04"), e.AccessCount,
							origin, tags, e.Content)
					}
				}
			case "forget":
				// /memory forget <id> — remove a bad memory directly, without
				// routing a request through the model. Destructive but
				// deliberate: it's an explicit user action on a specific id.
				if memMgr == nil {
					result = "Memory: not configured for this session"
				} else if len(args) < 2 || args[1] == "" {
					result = "Usage: /memory forget <id> (find ids with /memory list)"
				} else {
					if err := memMgr.Forget(ctx, args[1]); err != nil {
						result = fmt.Sprintf("Forget failed: %v", err)
					} else {
						result = fmt.Sprintf("Forgot memory %s", args[1])
					}
				}
			case "search":
				if memMgr == nil {
					result = "Memory: not configured for this session"
				} else if len(args) < 2 {
					result = "Usage: /memory search <query>"
				} else {
					query := strings.Join(args[1:], " ")
					entries := memMgr.Recall(ctx, query, 5)
					if len(entries) == 0 {
						result = "No matching memories found."
					} else {
						var sb strings.Builder
						sb.WriteString(fmt.Sprintf("Top %d memories for %q:\n\n", len(entries), query))
						for i, e := range entries {
							content := truncateRunes(e.Content, 120)
							sb.WriteString(fmt.Sprintf("%d. %s [%s] %.2f\n   %s\n\n", i+1, e.ID, e.Kind, e.Similarity, content))
						}
						result = strings.TrimRight(sb.String(), "\n")
					}
				}
			case "decay":
				if memMgr == nil {
					result = "Memory: not configured for this session"
				} else {
					removed, err := memMgr.Decay(ctx)
					if err != nil {
						result = fmt.Sprintf("Decay failed: %v", err)
					} else {
						result = fmt.Sprintf("Decay complete: removed %d stale memories.", removed)
					}
				}
			case "autorecall":
				// Toggle auto memory recall at runtime (mirrors /auto for bash
				// auto-approval). Requires memory to be configured; the agent
				// must exist (it always does by the time a prompt runs).
				//   /memory autorecall        - show current status
				//   /memory autorecall on     - inject top memories before each chat call
				//   /memory autorecall off    - suspend auto-injection (explicit recall tool still works)
				a := sess.Agent()
				if memMgr == nil || !memMgr.Enabled() {
					result = "Auto-recall: unavailable (memory not configured for this session)"
				} else if len(args) < 2 {
					if a != nil && a.AutoRecallEnabled() {
						result = "Auto-recall: ON (top memories injected before each chat call)"
					} else {
						result = "Auto-recall: OFF (use /memory autorecall on to enable)"
					}
				} else {
					switch args[1] {
					case "on":
						if err := s.bridge.SetAutoRecall(sess, a, true); err != nil {
							result = fmt.Sprintf("Could not enable auto-recall: %v", err)
						} else {
							result = "Auto-recall enabled. Top memories will be injected before each chat call."
						}
					case "off":
						if err := s.bridge.SetAutoRecall(sess, a, false); err != nil {
							result = fmt.Sprintf("Could not disable auto-recall: %v", err)
						} else {
							result = "Auto-recall disabled. Use the memory_recall tool for explicit lookups."
						}
					default:
						result = "Usage: /memory autorecall [on|off]"
					}
				}
			case "reembed":
				// Manually re-embed all entries under the model this process
				// opened the store with. Normally automatic on Open when the
				// model changes; this forces a rebuild (e.g. to recover from a
				// failed auto-migrate). Note the store is shared per directory
				// and pinned to the first opener's config, so a config edit
				// takes effect for re-embedding only after a restart.
				if memMgr == nil || !memMgr.Enabled() {
					result = "Memory: not configured for this session"
				} else {
					n, err := memMgr.ReEmbed(ctx)
					if err != nil {
						result = fmt.Sprintf("Re-embed failed after %d entries: %v", n, err)
					} else {
						result = fmt.Sprintf("Re-embed complete: %d memories re-embedded under the current model.", n)
					}
				}
			default:
				result = "Unknown memory subcommand. Use: /memory, /memory list [kind], /memory show <id>, /memory search <query>, /memory forget <id>, /memory decay, /memory autorecall [on|off], /memory reembed"
			}
		}

	case "auto":
		// Toggle LLM risk-assessment auto mode at runtime.
		//   /auto        - show current status
		//   /auto on     - enable (requires autoMode.assessorModel in config)
		//   /auto off    - disable (fall back to interactive permission dialog)
		cfg := sess.AutoMode
		if len(args) == 0 {
			if s.bridge.RiskAssessor(sess.ID) != nil {
				result = fmt.Sprintf("Auto mode: ON (assessor %s)", autoModeModel(cfg))
			} else if cfg != nil && cfg.AssessorModel != "" {
				result = fmt.Sprintf("Auto mode: OFF (assessor %s configured — /auto on)", cfg.AssessorModel)
			} else {
				result = "Auto mode: OFF (no assessorModel configured — set autoMode.assessorModel in config)"
			}
		} else {
			switch args[0] {
			case "on":
				if err := s.bridge.SetAutoMode(sess.ID, cfg, true); err != nil {
					result = fmt.Sprintf("Could not enable auto mode: %v", err)
				} else {
					result = fmt.Sprintf("Auto mode enabled (assessor %s). Safe bash commands run without a prompt.", autoModeModel(cfg))
				}
			case "off":
				if err := s.bridge.SetAutoMode(sess.ID, cfg, false); err != nil {
					result = fmt.Sprintf("Could not disable auto mode: %v", err)
				} else {
					result = "Auto mode disabled. Bash commands will prompt for approval."
				}
			default:
				result = "Usage: /auto [on|off]"
			}
		}

	case "vision":
		// Toggle image-captioning proxy at runtime.
		//   /vision        - show current status
		//   /vision on     - enable (requires visionProxy.captionModel in config)
		//   /vision off    - disable (images pass through to the main model)
		cfg := sess.VisionProxy
		if len(args) == 0 {
			if s.bridge.VisionCaptioner(sess.ID) != nil {
				result = fmt.Sprintf("Vision proxy: ON (captioner %s)", visionProxyModel(cfg))
			} else if cfg != nil && cfg.CaptionModel != "" {
				result = fmt.Sprintf("Vision proxy: OFF (captioner %s configured — /vision on)", cfg.CaptionModel)
			} else {
				result = "Vision proxy: OFF (no captionModel configured — set visionProxy.captionModel in config)"
			}
		} else {
			switch args[0] {
			case "on":
				if err := s.bridge.SetVisionProxy(sess.ID, cfg, true); err != nil {
					result = fmt.Sprintf("Could not enable vision proxy: %v", err)
				} else {
					result = fmt.Sprintf("Vision proxy enabled (captioner %s). Images will be captioned to text.", visionProxyModel(cfg))
				}
			case "off":
				if err := s.bridge.SetVisionProxy(sess.ID, cfg, false); err != nil {
					result = fmt.Sprintf("Could not disable vision proxy: %v", err)
				} else {
					result = "Vision proxy disabled. Images pass through to the main model."
				}
			default:
				result = "Usage: /vision [on|off]"
			}
		}

	case "cron":
		// List the scheduled prompts owned by this session.
		var sched bridge.CronScheduler
		if s.engine != nil {
			sched = s.engine.CronScheduler()
		}
		if sched == nil || !sched.Enabled() {
			result = "Cron: not enabled for this session (no cron scheduler configured)."
		} else {
			entries, err := sched.List(ctx, cron.ListArgs{SessionID: sess.ID})
			if err != nil {
				result = fmt.Sprintf("Error listing cron schedules: %v", err)
			} else if len(entries) == 0 {
				result = "No scheduled prompts for this session."
			} else {
				var sb strings.Builder
				sb.WriteString(fmt.Sprintf("%d scheduled prompt(s):\n\n", len(entries)))
				for _, e := range entries {
					next := "—"
					if !e.NextFire.IsZero() {
						next = e.NextFire.Format("2006-01-02 15:04 MST")
					}
					last := "never"
					if !e.LastFire.IsZero() {
						last = e.LastFire.Format("2006-01-02 15:04 MST")
					}
					state := "active"
					if e.Paused {
						state = "paused"
					}
					oneOff := "recurring"
					if e.OneOff {
						oneOff = "one-off"
					}
					sb.WriteString(fmt.Sprintf("- id=%s  title=%q  schedule=%q  policy=%s  %s  %s  next=%s  last=%s  runs=%d\n",
						e.ID, e.Title, e.Schedule, e.CollisionPolicy, oneOff, state, next, last, e.RunCount))
				}
				result = strings.TrimRight(sb.String(), "\n")
			}
		}

	case "skills":
		result = s.skillsCommand(ctx, sess, args)

	default:
		result = fmt.Sprintf("Unknown command: /%s\nType /help for available commands.", cmd)
	}

	return result, true
}

// autoModeModel returns the assessor model name from a session auto-mode
// config, or a placeholder if the config or model is unset.
func autoModeModel(cfg *acp.SessionAutoModeConfig) string {
	if cfg == nil || cfg.AssessorModel == "" {
		return "(unconfigured)"
	}
	return cfg.AssessorModel
}

// visionProxyModel returns the captioner model name from a session vision-proxy
// config, or a placeholder if the config or model is unset.
func visionProxyModel(cfg *acp.SessionVisionProxyConfig) string {
	if cfg == nil || cfg.CaptionModel == "" {
		return "(unconfigured)"
	}
	return cfg.CaptionModel
}

// detectFn is the detection entry point, indirected so tests can stub out the
// probing (which otherwise reaches the local daemon and the network).
var detectFn = modeldetect.DetectAll

// detectModels runs provider detection and renders the result. When save is
// true the proposal is merged into the live config and persisted; existing
// entries are never overwritten, so re-running it on a tuned config only adds
// what is new. The freshly added models become selectable via /model without a
// restart, because the bridge reads the same config slice.
func (s *server) detectModels(ctx context.Context, save bool) string {
	report := detectFn(ctx, true)
	proposal := modeldetect.Propose(report)

	out := modeldetect.FormatReport(report) + "\n" + modeldetect.FormatProposal(proposal)

	if !save {
		if !proposal.Empty() {
			out += "\nNothing has been saved. Use /detect save to add these to your config."
		}
		return out
	}

	if s.engine == nil || s.engine.cfg == nil {
		return out + "\nCannot save: no config loaded."
	}
	if proposal.Empty() {
		return out + "\nNothing to save."
	}

	added := proposal.Apply(s.engine.cfg)
	if added == 0 {
		return out + "\nAll detected models are already in your config."
	}
	if err := s.engine.cfg.Save(); err != nil {
		return out + fmt.Sprintf("\nSave failed: %v", err)
	}
	// Keep the bridge's selectable list in step with what was just written, so
	// /models and /model see the new entries immediately.
	if s.bridge != nil {
		s.bridge.SetConfigModels(s.engine.cfg.Models)
	}
	return out + fmt.Sprintf("\nAdded %d model(s) to your config. Use /models to list them.", added)
}

// providerLabel extracts a short provider tag from a model spec for display in
// /models. A spec like "ollama:granite4:latest" yields "ollama"; a spec with no
// provider prefix yields "default".
func providerLabel(modelSpec string) string {
	if idx := strings.IndexByte(modelSpec, ':'); idx > 0 {
		return modelSpec[:idx]
	}
	return "default"
}

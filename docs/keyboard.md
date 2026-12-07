# Keyboard and terminal

## Shortcuts

| Key                                    | Action                                      |
| -------------------------------------- | ------------------------------------------- |
| `Enter`                                | Send (busy: steer the running turn) |
| `Tab`                                  | Busy: queue the text as a follow-up for after the turn |
| `Shift+Tab`                            | Toggle session **accept edits** mode (auto-accept in-workspace edits/writes; off by default) |
| `Alt+↑` / `Alt+↓`                      | Copy queued follow-ups into the input, newest first / back toward newest |
| `↑` / `↓` or `Ctrl+P` / `Ctrl+N`       | Prompt history                              |
| `Shift+Enter` / `Ctrl+J` / `Alt+Enter` | Newline                                     |
| `@`                                    | File mention picker (gitignore-aware; Tab/Enter insert) |
| `Tab` (in `/model`)                    | Cycle the model's reasoning levels (off → its supported values) |
| `Esc`                                  | Busy: interrupt and send pending steers, else cancel the turn (queued follow-ups return to the input); denies an open permission prompt |
| `Esc` `Esc`                            | With a draft in the input and nothing else to dismiss: the first `Esc` shows "Esc again to clear"; a second one within a second clears the draft. Typing or waiting cancels it |
| `Ctrl+L`                               | Open the changes panel and focus it; focus an open one; close a focused one (`/diff` toggles open/closed) |
| `Ctrl+C`                               | Interrupt → clear queue → quit |
| Mouse / `PgUp` / `PgDn`                | Scroll                                      |
| Drag transcript                        | Select text and copy on release |

## Follow-up queue

While the agent is working there are two ways to add a message:

- **Steer** — `Enter`. The message joins the running turn at its next tool boundary (or right after the model's final answer), so the agent sees it without stopping. Until then it is listed above the input under **Steering**. `Esc` interrupts the turn and sends the oldest pending steer right away; any others stay pending.
- **Queue** — `Tab`. Listed under **Queued**. The message waits and starts its own turn once this one ends; queued messages go out one at a time, oldest first. `Alt+↑` copies the newest queued message into the input (again for older ones; `Alt+↓` goes back toward newer and then empties the input) without removing it; sending the copy adds it at the bottom of the queue.

`Esc` with nothing steered cancels the turn and moves any steers and queued messages back into the input, one per line, above a draft already there. A steer the agent never picked up before the turn ended is sent as the next turn. A skill command (`/review …`) is queued rather than steered. `Ctrl+C` interrupts, then clears any remaining queued follow-ups, then quits.

## Changes panel

`Ctrl+L` or `/diff` opens a read-only panel on the right with the working
tree's changes against `HEAD` — staged, unstaged and untracked files together,
ignoring what `.gitignore` hides. The top lists files with their `+`/`-` counts;
below is the selected file's diff with line numbers and syntax highlighting.
It reloads when the agent finishes an `edit`, `write` or `bash` call, when a
turn ends, and when the terminal regains focus (`r` forces it).

It opens focused. While it has focus the keys go to the panel, not the composer;
the panel's left edge is drawn normally then and dimmed while the chat has the keys:

| Key                             | Action                                    |
| ------------------------------- | ----------------------------------------- |
| `↑` / `↓`, `k` / `j`            | Previous / next file                      |
| `←` / `→`, `h` / `l`, `+` / `-` | Widen / narrow the panel (25%–50%)        |
| `PgUp` / `PgDn`, `b` / `f`      | Scroll the diff a page                    |
| `Ctrl+U` / `Ctrl+D`             | Scroll the diff half a page               |
| `g` / `G`, `Home` / `End`       | Top / bottom of the diff                  |
| `r`                             | Reload from git                           |
| `Tab`                           | Hand focus back to the chat (panel stays); from the chat, `Tab` with an empty input focuses the panel |
| `Esc`, `q`, `Ctrl+L`            | Close                                     |

The mouse works too: click a file to select it, click the panel to focus it,
drag the left border to resize it, and wheel over it to scroll the diff.
Clicking the chat returns focus there. A permission or question prompt always
takes the keys, so it can be answered with the panel open.

**Quote code into your message:** drag over the diff to select it. On release the
selection goes into the composer, and the cursor is left on a fresh line below it,
so the next thing you type is your comment. It starts with a header naming the
file and lines, in the `@path#L120-134` form the agent reads from file mentions
and IDE references; the path is relative to the directory you started zeta in.

Selecting any added or removed line quotes whole lines with their `+`/`-` markers
in a `diff` block, so what changed stays clear. The numbers are the new file's;
when only removed lines are selected they are the old file's and the header says
`(removed)`, since the file on disk no longer has them. A selection that crosses
hunks gets a `...` line where lines are skipped:

````
@internal/tui/changes.go#L120-122
```diff
 context line
-removed line
+added line
```
▏
````

Selecting only unchanged lines quotes the code itself: one line stays inline
(``@path#L12 `code` ``) and several become a fenced block in the file's language,
cut at the cells you dragged. A line that is cut off on screen is taken whole.
Line numbers in the gutter are never copied as text. A plain click selects
nothing.

The panel defaults to 40% of the width and can be resized from 25% up to 50%
(by dragging its left border or with `←`/`→`, `h`/`l`, `+`/`-` while focused);
the chat keeps the rest. Terminals narrower than 110 columns have no room for
both, so the panel fills the screen while open.

## File mentions

Type `@` in the composer to fuzzy-find a workspace file (respects `.gitignore` via ripgrep). Tab or Enter inserts `@path` and a trailing space; Esc closes the list without clearing the draft. The list opens as you type or edit a mention; moving the cursor onto an existing `@path` (or recalling an earlier prompt that contains one) does not open it.

## File drop

Drop a file (or several) from your file manager onto the window and its path lands in the prompt: a space is added before it when the cursor follows text, and one after it, so the path stays its own token. Dropped image files still attach as `[Image N]`.

## Multiple-choice questions

Sometimes the agent asks a multiple-choice question (plus a freeform row, shown
as **Type an answer**):

| Key         | Action                   |
| ----------- | ------------------------ |
| `↑` / `↓`   | Move                     |
| `Enter`     | Confirm                  |
| `1`–`9`     | Jump to option           |
| Type        | Fill the freeform answer |
| `←` / `→`   | Another question         |
| `Esc`       | Cancel the turn          |

Typing goes to the freeform row on its own — there is no key to focus it, and
`↑`/`↓` hand the keys back to the list.

Permission prompts use the same keys (row numbers only move; `Enter`
confirms). No panel binds a bare letter, so typing while a prompt is open never
answers it — see [Permissions](permissions.md). On a permission prompt `Esc`
denies rather than cancelling the turn (`Ctrl+C` aborts the turn); on the ask
panel `Esc` cancels as usual.

## Terminal notes

`Shift+Enter` works best in terminals that report modified keys (Kitty keyboard protocol): Ghostty, Kitty, iTerm2 3.5+, Alacritty, WezTerm (`enable_kitty_keyboard = true`).

If `Shift+Enter` is remapped (common in iTerm), remove that binding or use `Ctrl+J` / `Alt+Enter` for newlines.

**Copy:** drag in the transcript to select; releasing the mouse copies to the clipboard. Leaving the terminal mid-drag counts as release.

**Program status (OSC 7501):** Zeta reports its live state (`idle`, `working`, `blocked` with `permission`/`question`/`auth`, `done`, `error`, and `clear` on exit) via [OSC 7501](https://www.superlogical.com/rex/docs/build/program-status) (`app=zeta`), so supporting terminals and multiplexers can show tab indicators, spinners, or attention badges without scraping the screen. Focusing the terminal or interacting after a finished turn clears `done`/`error` back to `idle`.

---
version: alpha
name: Cot
description: Web UI for running coding-agent sessions on your own machine.
colors:
  canvas: "#fcfcfc"
  ground: "#fafafa"
  raised: "#ffffff"
  selected: "#e9e9ec"
  message: "#eeeef0"
  action: "#1b4ed8"
  on-action: "#ffffff"
  link: "#1d4ed8"
  ink: "#18181b"
  ink-soft: "#63636c"
  ink-medium: "#3f3f46"
  on-ink: "#fafafa"
  line: "#e4e4e7"
  edge: "#d4d4d8"
  fill: "#18181b0a"
  fill-hover: "#18181b14"
  scrim: "#09090b52"
  machine: "#f6f6f7"
  machine-raised: "#ebebee"
  terminal: "#fcfcfc"
  machine-ink: "#18181b"
  machine-ink-soft: "#63636c"
  machine-line: "#e4e4e7"
  live: "#10b981"
  success-text: "#047857"
  success-tint: "#10b9811f"
  warning-text: "#a8460b"
  warning-tint: "#f59e0b21"
  danger-text: "#b91c1c"
  danger-tint: "#ef44441a"
  merged-text: "#6d28d9"
  merged-tint: "#8b5cf61f"
  diff-add: "#047857"
  diff-add-tint: "#10b9811a"
  diff-del: "#b91c1c"
  diff-del-tint: "#ef444417"
  code-yellow: "#92600a"
  code-blue: "#1d4ed8"
  code-magenta: "#7c3aed"
  code-cyan: "#0e7490"
typography:
  display:
    fontFamily: Inter
    fontSize: 30px
    lineHeight: 36px
    fontWeight: 400
    letterSpacing: -0.022em
  heading:
    fontFamily: Inter
    fontSize: 20px
    lineHeight: 28px
    fontWeight: 600
    letterSpacing: -0.015em
  lead:
    fontFamily: Inter
    fontSize: 18px
    lineHeight: 26px
    fontWeight: 400
    letterSpacing: -0.01em
  title:
    fontFamily: Inter
    fontSize: 14px
    lineHeight: 20px
    fontWeight: 500
  prose:
    fontFamily: Inter
    fontSize: 15px
    lineHeight: 24px
    fontWeight: 400
  body:
    fontFamily: Inter
    fontSize: 14px
    lineHeight: 20px
    fontWeight: 400
  label:
    fontFamily: Inter
    fontSize: 14px
    lineHeight: 20px
    fontWeight: 500
  caption:
    fontFamily: Inter
    fontSize: 12px
    lineHeight: 16px
    fontWeight: 400
  code:
    fontFamily: JetBrains Mono
    fontSize: 13px
    lineHeight: 21px
    fontWeight: 400
  code-small:
    fontFamily: JetBrains Mono
    fontSize: 12px
    lineHeight: 18px
    fontWeight: 400
rounded:
  code: 6px
  control: 8px
  tile: 10px
  card: 16px
  pill: 999px
spacing:
  gutter: 6px
  control: 8px
  stack: 12px
  card: 16px
  section: 28px
components:
  button-primary:
    backgroundColor: "{colors.action}"
    textColor: "{colors.on-action}"
    typography: "{typography.label}"
    rounded: "{rounded.control}"
    height: 32px
    padding: 0 12px
  button-secondary:
    backgroundColor: "{colors.raised}"
    textColor: "{colors.ink}"
    typography: "{typography.label}"
    border: "1px {colors.edge}"
    rounded: "{rounded.control}"
    height: 32px
    padding: 0 12px
  button-secondary-hover:
    backgroundColor: "{colors.fill}"
    textColor: "{colors.ink}"
  button-danger:
    backgroundColor: "{colors.danger-text}"
    textColor: "{colors.on-ink}"
    typography: "{typography.label}"
    rounded: "{rounded.control}"
    height: 32px
    padding: 0 12px
  panel:
    backgroundColor: "{colors.raised}"
    textColor: "{colors.ink}"
    rounded: "{rounded.card}"
    padding: 16px
  session-row:
    textColor: "{colors.ink}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: 8px
  session-row-selected:
    backgroundColor: "{colors.selected}"
    textColor: "{colors.ink}"
  status-pill:
    backgroundColor: "{colors.fill}"
    textColor: "{colors.ink-medium}"
    typography: "{typography.caption}"
    rounded: "{rounded.pill}"
    padding: 3px 9px
  status-pill-waiting:
    backgroundColor: "{colors.warning-tint}"
    textColor: "{colors.warning-text}"
  status-pill-error:
    backgroundColor: "{colors.danger-tint}"
    textColor: "{colors.danger-text}"
  user-message:
    backgroundColor: "{colors.message}"
    textColor: "{colors.ink}"
    typography: "{typography.prose}"
    rounded: "{rounded.card}"
    padding: 8px 14px
  tool-card:
    backgroundColor: "{colors.machine}"
    textColor: "{colors.machine-ink}"
    rounded: "{rounded.tile}"
    padding: 11px 13px
  terminal:
    backgroundColor: "{colors.terminal}"
    textColor: "{colors.machine-ink}"
    typography: "{typography.code}"
    rounded: "{rounded.tile}"
    padding: 14px
  composer:
    backgroundColor: "{colors.raised}"
    textColor: "{colors.ink}"
    border: "1px {colors.line}"
    typography: "{typography.prose}"
    rounded: "{rounded.card}"
    padding: 8px
---

## Overview

Cot is where people start coding agents, follow their work, approve actions and review changes. The interface is crisp, quiet and almost monochrome: neutral greys on near-white in light, on true black in dark, with one blue for the main action. The agent's work is the most colourful thing on screen.

The look and the layout take after [T3 Code](https://github.com/pingdotgg/t3code): its greys, its sidebar of sessions, its details card and its composer. Cot keeps its own name, logo and icons, and is not affiliated with T3 Code. Never copy that project's name, logo or artwork.

People work with sessions. Never show or name the sandbox behind one.

## Colors

- `canvas` is the page: the thread, the side panel and settings pages sit on it. `ground` is the sidebar, a shade off it in light and the same in dark; a `line` divides the two. `raised` is what comes forward: the composer, approvals, cards, menus and dialogs.
- `selected` is the open session, section or panel button. `message` is what the user wrote in the thread. Both are plain fills without an edge.
- `machine` and `terminal` hold what a machine prints or reads: code blocks, tool output, diffs, the file editor and the terminal. They follow the theme, light in light and dark in dark, with a `machine-line` edge.
- Every neutral is a true grey. Do not tint them.
- `action` is the one colour for the primary button and the send button. Links in agent messages are `link`; links in the app's own text are `ink` with an underline.
- Hue otherwise means status, and only these: green for live or passed, amber for waiting on the user or asking for their care before they go on, red for failed or destructive, violet (`merged-text`) for a merged pull request.
- Two exceptions: the syntax colours (`code-*`) on machine panels, and a project's monogram, whose hue comes from its name so that projects can be told apart.
- Never signal status by colour alone; keep the word next to it, or in the heading above it.
- Put `ink-soft` on `canvas`, `ground`, `raised`, `selected` or `message` only. On tints use the matching `-text` colour. On machine panels the dimmest text is `machine-ink-soft`.
- `live` is for dots, not text.
- The app icon is a placeholder. Take no colours from it.

## Themes

Light is the default token set above. Dark replaces these values and changes nothing else: same type, spacing, shapes and layout.

| Token | Dark |
| --- | --- |
| `canvas` | `#000000` |
| `ground` | `#000000` |
| `raised` | `#111111` |
| `selected` | `#222222` |
| `message` | `#1e1e1e` |
| `action` | `#346bf1` |
| `on-action` | `#ffffff` |
| `link` | `#60a5fa` |
| `ink` | `#f5f5f5` |
| `ink-soft` | `#a3a3a3` |
| `ink-medium` | `#d4d4d4` |
| `on-ink` | `#0a0a0a` |
| `line` | `#ffffff1a` |
| `edge` | `#ffffff29` |
| `fill` | `#ffffff12` |
| `fill-hover` | `#ffffff1f` |
| `scrim` | `#000000a6` |
| `machine` | `#0c0c0c` |
| `machine-raised` | `#1c1c1c` |
| `terminal` | `#000000` |
| `machine-ink` | `#f5f5f5` |
| `machine-ink-soft` | `#a3a3a3` |
| `machine-line` | `#ffffff1a` |
| `live` | `#34d399` |
| `success-text` | `#34d399` |
| `success-tint` | `#10b98126` |
| `warning-text` | `#fbbf24` |
| `warning-tint` | `#f59e0b29` |
| `danger-text` | `#f87171` |
| `danger-tint` | `#ef444429` |
| `merged-text` | `#c4b5fd` |
| `merged-tint` | `#8b5cf633` |
| `diff-add` | `#34d399` |
| `diff-add-tint` | `#10b98121` |
| `diff-del` | `#f87171` |
| `diff-del-tint` | `#ef444421` |
| `code-yellow` | `#fbbf24` |
| `code-blue` | `#60a5fa` |
| `code-magenta` | `#c4b5fd` |
| `code-cyan` | `#22d3ee` |

- **Depth is lightness.** `canvas` and `ground` are black, raised things are lighter, and hairlines do the rest. Avoid milky grey fills over large areas.
- Shadows barely show on dark. Floating things rely on `raised` and the hairline.
- Follow the system setting by default, with a System, Light or Dark choice that is remembered. Apply it before the first paint so the page never flashes the other theme.
- Switch everything together, including `color-scheme`, scrollbars, form controls and the xterm theme. Switching is instant, without a transition.
- Components use roles only, never a raw colour or a per-theme exception. Check every new screen in both themes.

## Typography

- Three weights, each with one job: 400 for text, 500 for things you act on or pick out (buttons, labels, `title`, the open session), 600 for `heading` and bold in messages. Never go above 600. `display` stays at 400: at its size, weight would shout. Colour stays quiet, so headings carry the structure of a screen.
- A heading is set in a heading role, not by adding weight to body text. Setting labels and form labels are `label`, not `title`.
- `display` is for the new-session page and sign-in. `heading` opens every other page. `title` names a session, a card, a dialog or a section inside a page.
- `lead` is the large 400 sentence of a two-tone statement, never a heading. **Two-tone lead-in:** where a short statement is followed by its explanation, set the first sentence in `ink` and the rest in `ink-soft`. Use it for page intros, empty states and setup help. Do not apply it to agent messages, which are plain `ink`.
- `prose` is for the conversation: what the user and the agent write. The rest of the app uses `body` and smaller. Paragraphs and lists in agent messages stop at 72 characters; code blocks, diffs and tables use the full width.
- Inter loads with its optical-size axis, so `display` and `heading` get Inter's display cut, which is tighter and sharper. Keep `font-optical-sizing: auto`.
- Headings balance their lines (`text-wrap: balance`); agent messages avoid single-word last lines (`text-wrap: pretty`).
- Write headings and labels in sentence case, with no uppercase tracking.
- Use mono for anything a machine reads or prints: commands, paths, branches, diffs, tokens. Use tabular numerals for times and counts.
- Bundle Inter (with its weight and optical-size axes) and JetBrains Mono with the UI. The content security policy blocks font CDNs, and Cot must work offline.

## Layout

- Scrollbars are thin and hidden until the pointer or the keyboard focus is in the area. They use `scroll`, or `machine-scroll` on machine panels.
- The shell is two flat columns: the sidebar on `ground`, a `line`, and the page on `canvas`. The sidebar has the toggle and Cot's name on top, then search and New session in one row, then the sessions, and Settings and Automations as icons at the bottom. The toggle stays in the top-left corner when the sidebar is hidden, with search next to it; in the Mac app it sits beside the window buttons and there is no title bar.
- A session's header is part of the page, not a panel: the project and the title as a path ("app / Fix the tests") with the session menu next to it, the status, and the buttons of the details and the side panels, which are icons (Changes also shows its totals). In the Mac app it is the title bar and moves the window.
- A session has three places: the rail of sessions, the thread, and an optional side panel for changes, files, the terminal or a preview of the session's web app. The buttons in the header open and close it; there is no button for the thread, which is always there. The side panel is flat, on `canvas`, and takes the full height of the window, beside the header too; a single `line` divides it from the header and the thread. Where there is no room for both, it covers the thread under the header. The line can be dragged, also with the arrow keys, and Cot remembers the width.
- **Details:** where there is room beside the chat (1000px without the sidebar) and no side panel is open, a `raised` card on the right says where the agent works (agent, environment, repositories) and what became of it (branch, Git actions, pull requests, changes). Its button in the header hides it, and Cot remembers that. Without it, the environment and the branch stand under the title and the Git actions float over the chat.
- In the rail, put sessions that wait on the user where they cannot be missed, grouped apart from those that are working. Order follows the conversation: looking at a session never moves it.
- Inside a panel, separate sections with space first, then a single `line` hairline.
- Below tablet width, show one place at a time and keep the composer reachable.

## Elevation & Depth

- Panels, cards and rows are flat. Their edge is an inset 1px `line`, or `machine-line` on machine panels. The composer and approvals add a 1px shadow at most.
- Only things that float get a real shadow: menus, dialogs, toasts and the Git actions over the chat, with one soft neutral shadow and a hairline (`--shadow-float`).
- Nothing is translucent but the scrim behind a dialog.

## Shapes

- Buttons, form fields, option pickers, session rows and icon buttons are controls (`control`). Badges, meters and the round send button are pills.
- Tool output, plans and settings groups are tiles. The composer, approvals, what the user wrote, the details, menus and dialogs are cards. Code inside a tile uses `code`.
- A nested shape never has a larger radius than its container.

## Components

- **Buttons:** one primary per view or decision. Everything else is secondary: `raised` with a 1px `edge` and `ink` text, so it never reads as disabled. Pickers outside a box look the same; inside a box with its own edge, such as the composer, they are only text and a chevron, with a `fill` on hover. Inputs also take the `edge`. Use danger only for the confirming button of a destructive action. Pressing scales to 0.97.
- **Focus:** a thin 1px `ink-soft` outline with a 1px offset on every control, `machine-ink` on machine panels. On the composer the line runs along the box's own edge. Never remove it without a replacement.
- **Session row:** two lines. First the project, with its monogram ("app +2" with several repositories), and on the right the age and a mark for the status: an amber dot while it waits on the user, a pulsing `live` dot while it works, a check mark once it finished since the user last looked. The marks have no text beside them, because the group heading carries the status in words. Then the name, with the pull request's icon on the right. The branch, the agent and the current step stay out of the row. A pull request's icon is a pull-request icon in `success-text` while it is open, a merge icon in `merged-text` once it is merged, and the pull-request icon in `ink-soft` while it is a draft or if it was closed unmerged; the tooltip says the state in words. The tooltip has the full name, the request or the current step, and all repositories. Groups have a small heading and a count. A session that just waits for the next message, paused or not, shows no status.
- **Tool card:** a quiet line with an icon for the kind of step (read, search, command, edit, fetch), its target, and the counts in mono and the status in words on the right. The icon is red after a failure and pulses while the step runs. Opening it shows the output in a machine tile. Edits and failures start open. Show commands and edits as such, never as raw JSON. Never truncate output without a way to see the rest. Three or more finished steps in a row that only read, search, fetch or run something fold into one line that counts them. Edits and failures never fold.
- **Diff:** tint the whole line and keep the `+` and `-` signs. In the thread, show three unchanged lines around a change and fold the rest into a line that says how many.
- **Approval:** show the exact command or file in mono, once. Put it directly above the composer with Deny as secondary and Allow as primary. Use our short names for the options and write out what "Always allow" covers; keep the agent's names where ours would hide a difference. Ctrl or ⌘ with Enter allows and with Backspace denies, unless a message is being written.
- **File editor:** the list of files sits on `ground`, the file itself on `machine`. Syntax colours are the hues of the terminal (`code-*`). Say "Unsaved" in words. When the file changed underneath, keep both versions until the user chooses.
- **Preview:** the address row (back, reload, address, open in a tab) is Cot's; everything under its `line` is the app's, on white unless the app says otherwise, in both themes.
- **Git actions:** a row of the details, or one button floating over the end of the chat where the details are not shown, only while the agent rests and there is something to commit, push or open a pull request for. A merged pull request at the branch's commit leaves nothing to open. It names the furthest step, such as "Commit & create PR"; the arrow has the smaller ones. A click sends the agent a message that says what to do in each repository; there are no forms. Open pull requests are linked next to it. The diff view is for reading and commenting.
- **Tooltip:** a small floating label under the control, or above it where there is no room, with the control's keys after it in `ink-soft`, like "Open Files ⇧⌘E". It shows after the pointer rests for half a second, at once while another one is shown, and on keyboard focus. Give one to every icon-only button and every control with a key, through `tip()` in `apps/web/src/lib/keys.ts`; it also sets `aria-keyshortcuts`. Don't use the browser's `title` for these.
- **Keyboard:** every action can be reached from the keyboard, at least through the command palette (⌘K or Ctrl+K), which offers what the page can do now. Frequent actions get a key of their own in `apps/web/src/lib/keys.ts`, which also feeds the list under **?**. Single keys (`n`, `j`, `k`, `c`) wait while the user types; keys meant to work while typing use ⌘ or Ctrl. The terminal and the file editor keep their keys, apart from the ones that switch panels: ⌘⇧G, ⌘⇧E (Ctrl+Shift elsewhere, which terminals leave to the window) and Ctrl+`. Avoid keys the browser keeps (⌘N, ⌘T, ⌘W, ⌘,). Show a key in the tooltip of its control and in the palette (`Kbd` keycaps); never on the control itself, except in approvals.
- **Dialog:** it takes the keyboard and gives it back. Focus starts on the first field, or on Cancel when the action is destructive. Never use the browser's own `confirm`.
- **Composer:** text on top; below it attach and the mode on the left, and on the right plan and context usage (once the agent reports a figure), the agent, the model with its options, and a round `action` send button. All pickers are quiet: text and a chevron. A new session has the environment and the repositories in a row under the box. Messages that wait for the agent are listed directly above it.
- **Progress:** setup steps show while they happen and leave no trace in the thread. Only problems stay.
- **Menus:** rare or destructive actions live behind a "⋯" or the user's name, not in the header.
- **Credentials:** the connected ones in one list, broken first, each on one line: provider mark, name, status, then the account and when it last worked. A working one has only the "⋯" (Reconnect, Check again, Disconnect); a broken one also shows Reconnect as the primary button. The rest are chips under "Add". The provider's instructions are in the Connect dialog, not on the page.
- **Provider marks:** monochrome in `ink` on a `fill` tile, from Simple Icons (CC0) and bundled in `BrandIcon.tsx`. Never brand colours. A provider without a mark gets its initials.
- **Review comment:** a `raised` note inside the diff, under its line. All comments are sent together.
- **Empty and error states:** say what happened and what to do next, with one action.

## Motion

- Colour and opacity change in 150ms with `ease`. Movement uses `cubic-bezier(0.32, 0.72, 0, 1)`: 140ms for presses, 240–320ms for panels and pills that slide.
- A live dot pulses between 30% and 85% opacity every 1200ms. Only something that is running right now may loop.
- Do not animate streamed text, terminal output or layout while the user reads.
- With `prefers-reduced-motion`, drop transitions and loops and show the final state.

## Do's and Don'ts

- Do keep one accent of attention per screen: what waits on the user.
- Do reuse the named roles above. If a value is missing, add it here first.
- Don't use pure black or white for body text; pure black is for the dark canvas only.
- Don't use heavy shadows or gradients on cards.
- Don't use saturated fills outside status.
- Don't draw fake window chrome, such as traffic-light buttons, in the web UI.

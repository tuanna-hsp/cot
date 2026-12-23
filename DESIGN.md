---
version: alpha
name: Cot
description: Web UI for running coding-agent sessions on your own machine.
colors:
  canvas: "#ffffff"
  ground: "#f2f2f1"
  raised: "#ffffff"
  ink: "#181d16"
  ink-soft: "#6b6f6a"
  ink-medium: "#474c45"
  on-ink: "#f5f5f4"
  line: "#181d1626"
  edge: "#181d1633"
  fill: "#181d160e"
  fill-hover: "#181d161a"
  scrim: "#0b0d0a66"
  machine: "#191b18"
  machine-raised: "#252924"
  terminal: "#0d1117"
  machine-ink: "#ececea"
  machine-ink-soft: "#8c9489"
  machine-line: "#ececea24"
  live: "#2b8a3f"
  scroll: "#181d164d"
  machine-scroll: "#ececea4d"
  machine-live: "#56c271"
  machine-working: "#e89c6c"
  success-text: "#195c28"
  success-tint: "#2ea04324"
  warning-text: "#8c4d0f"
  warning-tint: "#dc802424"
  danger-text: "#8c2c1c"
  danger-tint: "#e86c5224"
  merged-text: "#6639a6"
  merged-tint: "#8957e524"
  diff-add: "#6ed488"
  diff-add-tint: "#56c27124"
  diff-del: "#f08a75"
  diff-del-tint: "#f08a751f"
typography:
  display:
    fontFamily: Inter
    fontSize: 34px
    lineHeight: 40px
    fontWeight: 400
    letterSpacing: -0.022em
  heading:
    fontFamily: Inter
    fontSize: 22px
    lineHeight: 28px
    fontWeight: 600
    letterSpacing: -0.018em
  lead:
    fontFamily: Inter
    fontSize: 21px
    lineHeight: 28px
    fontWeight: 400
    letterSpacing: -0.01em
  title:
    fontFamily: Inter
    fontSize: 15px
    lineHeight: 20px
    fontWeight: 600
    letterSpacing: -0.014em
  prose:
    fontFamily: Inter
    fontSize: 15px
    lineHeight: 24px
    fontWeight: 400
    letterSpacing: -0.005em
  body:
    fontFamily: Inter
    fontSize: 14px
    lineHeight: 20px
    fontWeight: 400
    letterSpacing: -0.005em
  label:
    fontFamily: Inter
    fontSize: 13px
    lineHeight: 18px
    fontWeight: 500
    letterSpacing: -0.012em
  caption:
    fontFamily: Inter
    fontSize: 11.5px
    lineHeight: 16px
    fontWeight: 400
  code:
    fontFamily: JetBrains Mono
    fontSize: 13px
    lineHeight: 21px
    fontWeight: 400
  code-small:
    fontFamily: JetBrains Mono
    fontSize: 11.5px
    lineHeight: 18px
    fontWeight: 400
rounded:
  code: 8px
  tile: 11px
  card: 14px
  pill: 999px
spacing:
  gutter: 6px
  control: 8px
  stack: 12px
  card: 16px
  section: 28px
components:
  button-primary:
    backgroundColor: "{colors.ink}"
    textColor: "{colors.on-ink}"
    typography: "{typography.label}"
    rounded: "{rounded.pill}"
    height: 32px
    padding: 0 14px
  button-secondary:
    backgroundColor: "{colors.raised}"
    textColor: "{colors.ink}"
    typography: "{typography.label}"
    border: "1px {colors.edge}"
    rounded: "{rounded.pill}"
    height: 32px
    padding: 0 14px
  button-secondary-hover:
    backgroundColor: "{colors.fill}"
    textColor: "{colors.ink}"
  button-danger:
    backgroundColor: "{colors.danger-text}"
    textColor: "{colors.on-ink}"
    typography: "{typography.label}"
    rounded: "{rounded.pill}"
    height: 32px
    padding: 0 14px
  panel:
    backgroundColor: "{colors.ground}"
    textColor: "{colors.ink}"
    rounded: "{rounded.card}"
    padding: 16px
  session-row:
    textColor: "{colors.ink}"
    typography: "{typography.label}"
    rounded: "{rounded.tile}"
    padding: 9px 10px
  session-row-selected:
    backgroundColor: "{colors.raised}"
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
    border: "1px {colors.edge}"
    typography: "{typography.body}"
    rounded: "{rounded.tile}"
    padding: 9px 10px
---

## Overview

Cot is where people start coding agents, follow their work, approve actions and review changes. The interface is crisp, quiet and almost monochrome: olive-tinted stone for the app in light, warm near-black (close to Claude's) in dark, obsidian for machine output. The agent's work is the most colourful thing on screen.

People work with sessions. Never show or name the sandbox behind one.

## Colors

- **The app and the machine are different materials.** Navigation, forms, prose and dialogs sit on `ground` and `raised`. Terminals, code blocks, tool output and diffs sit on `machine` or `terminal`, which are dark in both themes.
- `canvas` is the page: the thread, the side panel and settings pages sit on it. `ground` is the sidebar that floats over it. `raised` is what comes forward: the selected row, the composer, approvals, menus and dialogs. They are the same white in light and opposite ends in dark, so never swap them.
- Every neutral has an olive tint. Do not mix in blue-grey or pure grey.
- `ink` is the only action colour. Links are `ink` with an underline. Selection is a `raised` fill with a `line` hairline, not a hue.
- Hue means status, and only these: green for live or passed, amber for waiting on the user or asking for their care before they go on, red for failed or destructive, purple (`merged-text`) for a merged pull request, orange (`machine-working`) for activity on machine panels.
- Never signal status by colour alone; keep the word next to the dot.
- Put `ink-soft` on `canvas`, `ground` or `raised` only. On `fill` and tints use `ink-medium` or the matching `-text` colour. On machine panels the dimmest text is `machine-ink-soft`.
- `live` and `machine-live` are for dots, not text.
- The app icon is a placeholder. Take no colours from it.

## Themes

Light is the default token set above. Dark replaces these values and changes nothing else: same type, spacing, shapes and layout.

| Token | Dark |
| --- | --- |
| `canvas` | `#1f1e1d` |
| `ground` | `#262624` |
| `raised` | `#30302e` |
| `ink` | `#ececea` |
| `ink-soft` | `#9c9a92` |
| `ink-medium` | `#c2c0b6` |
| `on-ink` | `#1f1e1d` |
| `line` | `#ececea29` |
| `edge` | `#ececea33` |
| `fill` | `#ececea12` |
| `fill-hover` | `#ececea21` |
| `scrim` | `#1a1918b3` |
| `machine` | `#1a1918` |
| `machine-raised` | `#262624` |
| `terminal` | `#1a1918` |
| `machine-line` | `#ececea1f` |
| `live` | `#56c271` |
| `scroll` | `#ececea4d` |
| `success-text` | `#86d99b` |
| `success-tint` | `#56c27126` |
| `warning-text` | `#ecb776` |
| `warning-tint` | `#dc80242e` |
| `danger-text` | `#f2a08f` |
| `danger-tint` | `#e86c522e` |
| `merged-text` | `#c3a6f2` |
| `merged-tint` | `#a371f72e` |

- **Depth is lightness.** `canvas` is the darkest, panels are lighter, raised things lighter again. Machine panels go the other way: they are cut into the panel, darker than it, with a `machine-line` edge.
- Primary buttons turn light with dark text. Do not introduce a coloured button for dark.
- Dark keeps the olive tint. Do not use pure black, blue-black or pure white.
- Shadows barely show on dark. Floating things rely on `raised` and the hairline; deepen the shadow to `0 14px 36px rgba(0, 0, 0, 0.5)`.
- Follow the system setting by default, with a System, Light or Dark choice that is remembered. Apply it before the first paint so the page never flashes the other theme.
- Switch everything together, including `color-scheme`, scrollbars, form controls and the xterm theme. Switching is instant, without a transition.
- Components use roles only, never a raw colour or a per-theme exception. Check every new screen in both themes.

## Typography

- Three weights, each with one job: 400 for text, 500 for things you act on or pick out (buttons, tabs, labels, session names), 600 for headings (`heading`, `title`, and bold in messages). Never go above 600. `display` stays at 400: at its size, weight would shout. Colour stays quiet, so headings carry the structure of a screen.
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
- The shell is the page on `canvas` with the sidebar floating over it: a rounded `ground` card with the float shadow, inset by `gutter`. The sidebar toggle and search stay in the top-left corner whether the sidebar is shown or not; in the Mac app they sit beside the window buttons and there is no title bar.
- A session's header is part of the page, not a panel: the title with the session menu next to it, the status, and the side panel's buttons, which are icons (Changes also shows its totals). In the Mac app it is the title bar and moves the window.
- A session has three places: the rail of sessions, the thread, and an optional side panel for changes, files, the terminal or a preview of the session's web app. The buttons in the header open and close it; there is no button for the thread, which is always there. The side panel is flat, on `canvas`, and takes the full height of the window, beside the header too; a single `line` divides it from the header and the thread. Where there is no room for both, it covers the thread under the header. The line can be dragged, also with the arrow keys, and Cot remembers the width.
- In the rail, put sessions that wait on the user where they cannot be missed, grouped apart from those that are working. Order follows the conversation: looking at a session never moves it.
- Inside a panel, separate sections with space first, then a single `line` hairline.
- Below tablet width, show one place at a time and keep the composer reachable.

## Elevation & Depth

- Panels, cards and rows are flat. Their edge is an inset 1px `line`, or `machine-line` on machine panels.
- Only things that float get a shadow: the sidebar, the composer, menus, dialogs and toasts, with one soft olive-tinted shadow (`0 14px 36px rgba(24, 29, 22, 0.14)`) and a hairline.
- Menus may use frosted glass (`blur(14px) saturate(1.6)` over 90% opaque `raised`). Nothing else is translucent.

## Shapes

- Buttons, tabs, badges, option pickers and form fields (text inputs and selects) are pills. A field for text that runs over several lines is a tile.
- Session rows, tool cards, the composer and approvals are tiles. Panels and dialogs are cards. Code inside a tile uses `code`.
- A nested shape never has a larger radius than its container.

## Components

- **Buttons:** one primary per view or decision. Everything else is secondary: `raised` with a 1px `edge` and `ink` text, so it never reads as disabled. Pickers outside a box look the same; inside a box with its own edge, such as the composer, they are only text and a chevron, with a `fill` on hover. Inputs and the composer also take the `edge`. Use danger only for the confirming button of a destructive action. Pressing scales to 0.97.
- **Focus:** a thin 1px `ink-soft` outline with a 1px offset on every control, `machine-ink` on machine panels. On the composer the line runs along the box's own edge. Never remove it without a replacement.
- **Session row:** two lines. First the name, with an amber dot while it waits on the user or a pulsing `live` dot while it works. Then the request or the current step in mono, or else the repository ("app +2" with several), and the age. The group heading carries the status in words. A check mark after the name marks a session that finished since the user last looked; it is not a dot, so that it is not mistaken for one that works. A session with a pull request shows an icon after the name: a pull-request icon in `success-text` while it is open, a merge icon in `merged-text` once it is merged, and the pull-request icon in `ink-soft` while it is a draft or if it was closed unmerged; the tooltip says the state in words. The tooltip has the full name and all repositories. The session header shows the name and status only; repositories, branch and folder are in its "⋯" menu. Search appears from eight sessions. A session that just waits for the next message, paused or not, shows no status.
- **Tool card:** a quiet line on `ground` with a status dot, action and target on the left and counts in mono on the right. Opening it shows the output in a machine tile. Edits and failures start open. Show commands and edits as such, never as raw JSON. Never truncate output without a way to see the rest. Three or more finished steps in a row that only read, search, fetch or run something fold into one line that counts them. Edits and failures never fold.
- **Diff:** tint the whole line and keep the `+` and `-` signs. In the thread, show three unchanged lines around a change and fold the rest into a line that says how many.
- **Approval:** show the exact command or file in mono, once. Put it directly above the composer with Deny as secondary and Allow as primary. Use our short names for the options and write out what "Always allow" covers; keep the agent's names where ours would hide a difference. Ctrl or ⌘ with Enter allows and with Backspace denies, unless a message is being written.
- **File editor:** the list of files sits on `ground`, the file itself on `machine`. Syntax colours are the hues of the terminal (`ansi` in `apps/web/src/lib/theme.ts`), the one place besides it where hue does not mean status. Say "Unsaved" in words. When the file changed underneath, keep both versions until the user chooses.
- **Preview:** the address row (back, reload, address, open in a tab) is Cot's; everything under its `line` is the app's, on white unless the app says otherwise, in both themes.
- **Git actions:** one pill floating over the end of the chat, just above the composer, only while the agent rests and there is something to commit, push or open a pull request for. A merged pull request at the branch's commit leaves nothing to open. It names the furthest step, such as "Commit & create PR"; the arrow has the smaller ones. A click sends the agent a message that says what to do in each repository; there are no forms. Open pull requests are linked next to it. The diff view is for reading and commenting.
- **Tooltip:** a small floating label under the control, or above it where there is no room, with the control's keys after it in `ink-soft`, like "Open Files ⇧⌘E". It shows after the pointer rests for half a second, at once while another one is shown, and on keyboard focus. Give one to every icon-only button and every control with a key, through `tip()` in `apps/web/src/lib/keys.ts`; it also sets `aria-keyshortcuts`. Don't use the browser's `title` for these.
- **Keyboard:** every action can be reached from the keyboard, at least through the command palette (⌘K or Ctrl+K), which offers what the page can do now. Frequent actions get a key of their own in `apps/web/src/lib/keys.ts`, which also feeds the list under **?**. Single keys (`n`, `j`, `k`, `c`) wait while the user types; keys meant to work while typing use ⌘ or Ctrl. The terminal and the file editor keep their keys, apart from the ones that switch panels: ⌘⇧G, ⌘⇧E (Ctrl+Shift elsewhere, which terminals leave to the window) and Ctrl+`. Avoid keys the browser keeps (⌘N, ⌘T, ⌘W, ⌘,). Show a key in the tooltip of its control and in the palette (`Kbd` keycaps); never on the control itself, except in approvals.
- **Dialog:** it takes the keyboard and gives it back. Focus starts on the first field, or on Cancel when the action is destructive. Never use the browser's own `confirm`.
- **Composer:** text on top; below it attach, the agent on a new session, one pill for the model and its options, and the mode, all as quiet pickers (text and a chevron), then a round `ink` send button. Plan usage and context usage sit at the right of the row once the agent reports a figure; until then they are hidden. Messages that wait for the agent are listed directly above it.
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
- Don't use pure black or white for body text.
- Don't use heavy shadows or gradients on cards.
- Don't use saturated fills outside status.
- Don't draw fake window chrome, such as traffic-light buttons, in the web UI.

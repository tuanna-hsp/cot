import { indentWithTab } from "@codemirror/commands";
import { HighlightStyle, LanguageDescription, syntaxHighlighting } from "@codemirror/language";
import { languages } from "@codemirror/language-data";
import { Annotation, Compartment, EditorState, Prec, Transaction } from "@codemirror/state";
import { EditorView, keymap } from "@codemirror/view";
import { tags as t } from "@lezer/highlight";
import { basicSetup } from "codemirror";
import { useEffect, useRef } from "react";
import { ansi } from "../lib/theme";

// Loaded on demand: it is larger than the rest of the app.

const colors = HighlightStyle.define([
  { tag: t.comment, color: "var(--color-machine-ink-soft)" },
  { tag: [t.keyword, t.operatorKeyword, t.modifier], color: ansi.magenta },
  { tag: [t.string, t.special(t.string), t.regexp], color: "var(--color-diff-add)" },
  { tag: [t.number, t.bool, t.null, t.atom, t.typeName, t.className], color: ansi.yellow },
  { tag: [t.function(t.variableName), t.function(t.propertyName), t.tagName], color: ansi.blue },
  { tag: [t.propertyName, t.attributeName, t.definition(t.propertyName)], color: ansi.cyan },
  { tag: [t.heading, t.strong], fontWeight: "700" },
  { tag: t.emphasis, fontStyle: "italic" },
  { tag: [t.link, t.url], textDecoration: "underline" },
  { tag: t.invalid, color: "var(--color-diff-del)" },
]);

const theme = EditorView.theme({
  "&": { height: "100%", backgroundColor: "transparent", color: "var(--color-machine-ink)", fontSize: "var(--text-code)" },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": { fontFamily: "var(--font-mono)", lineHeight: "var(--text-code--line-height)" },
  ".cm-content": { caretColor: "var(--color-machine-ink)", padding: "8px 0" },
  ".cm-cursor": { borderLeftColor: "var(--color-machine-ink)" },
  ".cm-gutters": { backgroundColor: "var(--color-machine)", color: "var(--color-machine-ink-soft)", border: "none" },
  ".cm-activeLine, .cm-activeLineGutter": { backgroundColor: "var(--color-machine-raised)" },
  ".cm-activeLineGutter": { color: "var(--color-machine-ink)" },
  // Lies above the active line, or that would hide it.
  ".cm-selectionLayer": { zIndex: "-1" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground": { backgroundColor: "#8ab4f859" },
  ".cm-activeLine": { backgroundColor: "#ececea0a" },
  ".cm-selectionMatch, .cm-searchMatch": { backgroundColor: "#ecb77640" },
  ".cm-searchMatch-selected": { backgroundColor: "#ecb77680" },
  "&.cm-focused .cm-matchingBracket": { backgroundColor: "var(--color-machine-line)", outline: "1px solid var(--color-machine-ink-soft)" },
  ".cm-foldPlaceholder": { backgroundColor: "var(--color-machine-raised)", border: "none", color: "var(--color-machine-ink-soft)", padding: "0 6px" },
  ".cm-panels, .cm-tooltip": { backgroundColor: "var(--color-machine-raised)", color: "var(--color-machine-ink)", border: "none" },
  ".cm-panels": { borderTop: "1px solid var(--color-machine-line)" },
  ".cm-tooltip": { borderRadius: "var(--radius-code)", boxShadow: "var(--shadow-machine)" },
  ".cm-tooltip-autocomplete ul li[aria-selected]": { backgroundColor: "var(--color-machine-line)", color: "var(--color-machine-ink)" },
  ".cm-panel.cm-search": { fontFamily: "var(--font-sans)", padding: "8px 28px 8px 10px" },
  ".cm-panel.cm-search label": { fontSize: "var(--text-caption)" },
  ".cm-textfield": { backgroundColor: "var(--color-machine)", border: "1px solid var(--color-machine-line)", borderRadius: "var(--radius-code)", color: "inherit", fontSize: "var(--text-label)", padding: "3px 8px" },
  ".cm-button": { backgroundColor: "var(--color-machine)", backgroundImage: "none", border: "1px solid var(--color-machine-line)", borderRadius: "var(--radius-pill)", color: "inherit", fontSize: "var(--text-caption)", padding: "3px 10px" },
  ".cm-panel.cm-search [name=close]": { color: "inherit", fontSize: "18px", right: "8px", top: "4px" },
}, { dark: true });

const fromOutside = Annotation.define<boolean>();

// Files keep their line endings: the editor only splits lines at what the whole
// file uses, so that mixed ones come out as they went in.
export const lineEnd = (text: string) => (text.includes("\n") && !/(^|[^\r])\n/.test(text) ? "\r\n" : "\n");

export default function CodeEditor({ path, text, onChange, onSave }: { path: string; text: string; onChange: (text: string) => void; onSave: () => void }) {
  const el = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView>(null);
  const on = useRef({ onChange, onSave });
  on.current = { onChange, onSave };
  const first = useRef(text);
  const end = lineEnd(text);
  first.current = text;

  useEffect(() => {
    const language = new Compartment();
    const v = new EditorView({
      parent: el.current!,
      state: EditorState.create({
        doc: first.current,
        extensions: [
          Prec.highest(keymap.of([{ key: "Mod-s", preventDefault: true, run: () => { on.current.onSave(); return true; } }])),
          EditorState.lineSeparator.of(end),
          basicSetup, keymap.of([indentWithTab]), language.of([]), theme, syntaxHighlighting(colors),
          EditorView.contentAttributes.of({ "aria-label": `Contents of ${path}` }),
          EditorView.updateListener.of((u) => {
            if (u.docChanged && !u.transactions.some((tr) => tr.annotation(fromOutside))) on.current.onChange(u.state.sliceDoc());
          }),
        ],
      }),
    });
    view.current = v;
    v.focus();
    let gone = false;
    LanguageDescription.matchFilename(languages, path.slice(path.lastIndexOf("/") + 1))?.load().then(
      (l) => gone || v.dispatch({ effects: language.reconfigure(l) }),
      () => {}, // plain text then
    );
    return () => { gone = true; v.destroy(); view.current = null; };
  }, [path, end]);

  // The file changed elsewhere, or the edits were discarded.
  useEffect(() => {
    const v = view.current;
    if (!v || v.state.sliceDoc() === text) return;
    const pos = Math.min(v.state.selection.main.head, v.state.toText(text).length);
    v.dispatch({
      changes: { from: 0, to: v.state.doc.length, insert: v.state.toText(text) }, selection: { anchor: pos },
      annotations: [fromOutside.of(true), Transaction.addToHistory.of(false)],
    });
  }, [text]);

  return <div ref={el} className="h-full" data-testid="editor" />;
}

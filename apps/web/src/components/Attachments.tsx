import { useRef } from "react";
import type { ImageData } from "../lib/api";
import { CloseIcon, IconButton } from "./ui";
import { useCommands } from "../lib/keys";

export function AttachButton({ onFiles }: { onFiles: (f: File[]) => void }) {
  const input = useRef<HTMLInputElement>(null);
  useCommands([{ id: "attach", label: "Attach images…", group: "Message", run: () => input.current?.click() }]);
  return (
    <>
      <IconButton label="Attach images" tip="Attach images. You can also paste or drop them." onClick={() => input.current?.click()}>
        <svg className="size-4" viewBox="0 0 16 16" fill="none" aria-hidden><path d="m13.3 7.4-5.5 5.5a3.2 3.2 0 0 1-4.5-4.5L8.900 2.800a2.100 2.100 0 0 1 3 3L6.300 11.400a1.050 1.050 0 0 1-1.5-1.5l5.2-5.2" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" /></svg>
      </IconButton>
      <input ref={input} type="file" hidden multiple accept="image/png,image/jpeg,image/gif,image/webp" data-testid="image-input"
        onChange={(e) => { onFiles([...(e.target.files ?? [])]); e.target.value = ""; }} />
    </>
  );
}

export function Attachments({ images, onRemove }: { images: ImageData[]; onRemove: (at: number) => void }) {
  if (!images.length) return null;
  return (
    <ul className="flex flex-wrap gap-2 px-2 pt-1 pb-2" aria-label="Attached images">
      {images.map((i, at) => (
        <li key={at} className="relative">
          <img src={`data:${i.mime_type};base64,${i.data}`} alt={`Image ${at + 1}`} className="size-14 rounded-code object-cover" />
          <span className="pointer-events-none absolute inset-0 rounded-code shadow-hairline" />
          <button type="button" aria-label={`Remove image ${at + 1}`} onClick={() => onRemove(at)}
            className="absolute -top-1.5 -right-1.5 grid size-5 place-items-center rounded-pill bg-ink text-on-ink"><CloseIcon /></button>
        </li>
      ))}
    </ul>
  );
}

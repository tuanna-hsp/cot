import { useState } from "react";
import { imageURL, type ImageData } from "./api";

// Images attached to a message that is being written.

const types = ["image/png", "image/jpeg", "image/gif", "image/webp"];
const maxBytes = 3.5 * 1024 * 1024; // models take about 5 MB in base64
const maxEdge = 2000;

function encode(b: Blob): Promise<ImageData> {
  return new Promise((ok, fail) => {
    const r = new FileReader();
    r.onload = () => ok({ mime_type: b.type, data: String(r.result).split(",")[1] });
    r.onerror = () => fail(new Error("The image could not be read."));
    r.readAsDataURL(b);
  });
}

// Large screenshots are scaled down: the model would do the same.
async function shrink(f: Blob): Promise<Blob> {
  const img = await createImageBitmap(f).catch(() => null);
  if (!img) throw new Error("This file is not a readable image.");
  const scale = Math.min(1, maxEdge / Math.max(img.width, img.height));
  if (scale === 1 && f.size <= maxBytes) return f;
  const c = document.createElement("canvas");
  c.width = Math.round(img.width * scale);
  c.height = Math.round(img.height * scale);
  c.getContext("2d")!.drawImage(img, 0, 0, c.width, c.height);
  const to = (type: string) => new Promise<Blob | null>((ok) => c.toBlob(ok, type, 0.9));
  const png = f.type === "image/png" ? await to("image/png") : null;
  return (png && png.size <= maxBytes ? png : await to("image/jpeg")) ?? f;
}

const maxCount = 8;

export function useImages() {
  const [images, setImages] = useState<ImageData[]>([]);
  const [error, setError] = useState("");
  const add = async (files: Iterable<File>) => {
    setError("");
    for (const f of files) {
      try {
        if (!types.includes(f.type)) throw new Error("Only PNG, JPEG, GIF and WebP images can be attached.");
        const i = await encode(await shrink(f));
        setImages((l) => {
          if (l.length < maxCount) return [...l, i];
          setError(`At most ${maxCount} images fit in one message.`);
          return l;
        });
      } catch (e) {
        setError((e as Error).message);
      }
    }
  };
  return {
    images, setImages, error, add,
    remove: (at: number) => setImages((l) => l.filter((_, i) => i !== at)),
    // For the element that holds the composer.
    drop: {
      onPaste: (e: React.ClipboardEvent) => {
        const files = [...e.clipboardData.files];
        if (files.length) { e.preventDefault(); add(files); }
      },
      onDragOver: (e: React.DragEvent) => { if (e.dataTransfer.types.includes("Files")) e.preventDefault(); },
      onDrop: (e: React.DragEvent) => {
        if (!e.dataTransfer.files.length) return;
        e.preventDefault();
        add([...e.dataTransfer.files]);
      },
    },
  };
}

// The stored images of a message, to edit it.
export async function loadImages(session: string, ids: string[] = []): Promise<ImageData[]> {
  return Promise.all(ids.map(async (id) => encode(await (await fetch(imageURL(session, id))).blob())));
}

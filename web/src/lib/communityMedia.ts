// Client-side image rules shared by avatar and post image pickers. The server
// repeats these checks; the client ones only give immediate feedback.

export const ALLOWED_IMAGE_TYPES = ["image/png", "image/jpeg", "image/webp"];
export const MAX_AVATAR_BYTES = 2 * 1024 * 1024;
export const MAX_POST_IMAGE_BYTES = 4 * 1024 * 1024;
export const MAX_POST_IMAGES = 4;

export type ImageFileError = "type" | "size" | "count" | null;

export function validateImageFile(file: File, maxBytes: number): ImageFileError {
  if (!ALLOWED_IMAGE_TYPES.includes(file.type)) return "type";
  if (file.size > maxBytes) return "size";
  return null;
}

// Local preview for the selected avatar. Uses an object URL when available and
// falls back to a data URL so jsdom and locked-down browsers still preview.
export async function previewFile(file: File): Promise<string> {
  if (typeof URL !== "undefined" && typeof URL.createObjectURL === "function") {
    try {
      return URL.createObjectURL(file);
    } catch {
      // Fall through to FileReader.
    }
  }
  return await new Promise<string>((resolve) => {
    if (typeof FileReader === "undefined") {
      resolve("");
      return;
    }
    try {
      const reader = new FileReader();
      reader.onload = () => resolve(typeof reader.result === "string" ? reader.result : "");
      reader.onerror = () => resolve("");
      reader.readAsDataURL(file);
    } catch {
      resolve("");
    }
  });
}

export function isSafeImageUrl(raw: string | undefined | null): boolean {
  const value = (raw || "").trim();
  if (!value) return false;
  if (value.startsWith("/") && !value.startsWith("//")) return true;
  try {
    const url = new URL(value);
    return url.protocol === "http:" || url.protocol === "https:";
  } catch {
    return false;
  }
}

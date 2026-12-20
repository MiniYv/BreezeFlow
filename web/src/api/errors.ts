// One place for turning unknown failures into user-facing text.
export function errorMessage(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  if (typeof err === "string" && err) return err;
  return "request failed";
}

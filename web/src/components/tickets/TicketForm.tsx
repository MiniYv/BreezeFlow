import { useEffect, useRef, useState } from "react";
import { CheckCircle2, Copy, Eye } from "lucide-react";
import { Button } from "@/components/ui/Button";
import { useLocale } from "@/i18n";
import { generateTicketId, ticketFailureMessage, ticketsApi } from "@/api/tickets";
import type { TicketCategory, TicketSubmitInput, TicketSubmitReply } from "@/api/communityTypes";
import { collectDiagnostics, diagnosticsToText, readAppInfo, type DiagnosticsPayload } from "./diagnostics";

type Props = {
  onCreated: (result: TicketSubmitReply, meta: { title: string; category: TicketCategory }) => void;
  onViewTicket?: (id: string) => void;
};

const CATEGORIES: TicketCategory[] = ["bug", "suggestion", "compatibility", "other"];

const INPUT_CLASS =
  "w-full rounded-xl border border-black/10 bg-white px-3 py-2 text-sm text-flow-ink outline-none focus:border-flow-teal focus:ring-2 focus:ring-flow-teal/20";

// Field validation is fixed English per the ticket contract, independent of the
// panel locale.
function validateFields(title: string, content: string, contact: string): string {
  if (!title.trim()) return "Title is required.";
  if (title.trim().length > 100) return "Title must be 100 characters or less.";
  if (!content.trim()) return "Description is required.";
  if (content.length > 4000) return "Description must be 4000 characters or less.";
  if (contact.length > 200) return "Contact must be 200 characters or less.";
  return "";
}

export function TicketForm({ onCreated, onViewTicket }: Props) {
  const { t, locale } = useLocale();
  const ticketIdRef = useRef<string>("");
  if (!ticketIdRef.current) ticketIdRef.current = generateTicketId();

  const [category, setCategory] = useState<TicketCategory>("bug");
  const [title, setTitle] = useState("");
  const [content, setContent] = useState("");
  const [contact, setContact] = useState("");
  const [includeDiagnostics, setIncludeDiagnostics] = useState(false);
  const [preview, setPreview] = useState<DiagnosticsPayload | null>(null);
  const [previewText, setPreviewText] = useState("");
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState("");
  const [error, setError] = useState("");
  const [toastMessage, setToastMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<TicketSubmitReply | null>(null);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!toastMessage) return;
    const timer = window.setTimeout(() => setToastMessage(""), 6000);
    return () => window.clearTimeout(timer);
  }, [toastMessage]);

  const loadPreview = async (): Promise<DiagnosticsPayload | null> => {
    setPreviewLoading(true);
    setPreviewError("");
    try {
      const payload = await collectDiagnostics(locale);
      setPreview(payload);
      setPreviewText(diagnosticsToText(payload));
      return payload;
    } catch {
      setPreviewError(t("tickets.form.previewFailed"));
      return null;
    } finally {
      setPreviewLoading(false);
    }
  };

  const submit = async () => {
    setError("");
    setToastMessage("");
    const invalid = validateFields(title, content, contact);
    if (invalid) {
      setError(invalid);
      return;
    }
    setBusy(true);
    try {
      let diagnostics: DiagnosticsPayload | undefined;
      if (includeDiagnostics) {
        diagnostics = preview ?? (await loadPreview()) ?? undefined;
      }
      const info = await readAppInfo();
      const payload: TicketSubmitInput = {
        id: ticketIdRef.current,
        category,
        title: title.trim(),
        content,
        app_version: info.version,
        os: info.os,
      };
      if (contact.trim()) payload.contact = contact.trim();
      if (includeDiagnostics && diagnostics) payload.diagnostics = diagnostics;
      const res = await ticketsApi.submit(payload);
      setResult(res);
      onCreated(res, { title: title.trim(), category });
    } catch (err) {
      setToastMessage(ticketFailureMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const copyId = async () => {
    if (!result) return;
    try {
      if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
        await navigator.clipboard.writeText(result.id);
      }
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  const reset = () => {
    ticketIdRef.current = generateTicketId();
    setCategory("bug");
    setTitle("");
    setContent("");
    setContact("");
    setIncludeDiagnostics(false);
    setPreview(null);
    setPreviewText("");
    setPreviewError("");
    setError("");
    setResult(null);
    setCopied(false);
    setToastMessage("");
  };

  const toast = toastMessage ? (
    <div
      role="alert"
      data-testid="ticket-submit-error"
      className="fixed bottom-6 right-6 z-50 min-w-[320px] max-w-md rounded-xl border border-red-700/20 bg-red-600 px-4 py-3 text-sm text-white shadow-lg"
    >
      {toastMessage}
    </div>
  ) : null;

  if (result) {
    return (
      <section
        data-testid="ticket-success"
        className="rounded-2xl border border-black/5 bg-white/90 p-5 shadow-sm"
      >
        <div className="flex items-center gap-2 text-flow-teal">
          <CheckCircle2 className="h-5 w-5" />
          <h3 className="text-base font-semibold text-flow-ink">{t("tickets.form.successTitle")}</h3>
        </div>
        <p className="mt-1 text-sm text-flow-mute">{t("tickets.form.successHint")}</p>
        <div className="mt-4 rounded-xl bg-black/[0.03] p-3">
          <p className="text-[11px] text-flow-mute">{t("tickets.form.ticketId")}</p>
          <code data-testid="ticket-success-id" className="mt-1 block break-all font-mono text-sm text-flow-ink">
            {result.id}
          </code>
        </div>
        <div className="mt-4 flex flex-wrap gap-2">
          <Button variant="ghost" size="sm" onClick={() => void copyId()} testId="ticket-copy">
            <Copy className="h-3.5 w-3.5" />
            {copied ? t("tickets.form.copied") : t("tickets.form.copy")}
          </Button>
          {onViewTicket ? (
            <Button variant="subtle" size="sm" onClick={() => onViewTicket(result.id)} testId="ticket-success-view">
              {t("tickets.form.viewTicket")}
            </Button>
          ) : null}
          <Button size="sm" onClick={reset} testId="ticket-success-new">
            {t("tickets.form.newTicket")}
          </Button>
        </div>
        {toast}
      </section>
    );
  }

  return (
    <section data-testid="ticket-form" className="rounded-2xl border border-black/5 bg-white/90 p-5 shadow-sm">
      <h3 className="text-base font-semibold text-flow-ink">{t("tickets.form.heading")}</h3>
      <div className="mt-4 space-y-3">
        <div>
          <label htmlFor="ticket-category" className="mb-1 block text-xs text-flow-mute">
            {t("tickets.form.category")}
          </label>
          <select
            id="ticket-category"
            data-testid="ticket-category"
            className={INPUT_CLASS}
            value={category}
            onChange={(event) => setCategory(event.target.value as TicketCategory)}
          >
            {CATEGORIES.map((item) => (
              <option key={item} value={item}>
                {t(`tickets.categories.${item}`)}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor="ticket-title" className="mb-1 block text-xs text-flow-mute">
            {t("tickets.form.title")}
          </label>
          <input
            id="ticket-title"
            data-testid="ticket-title"
            className={INPUT_CLASS}
            maxLength={120}
            placeholder={t("tickets.form.titlePlaceholder")}
            value={title}
            onChange={(event) => setTitle(event.target.value)}
          />
        </div>
        <div>
          <label htmlFor="ticket-content" className="mb-1 block text-xs text-flow-mute">
            {t("tickets.form.content")}
          </label>
          <textarea
            id="ticket-content"
            data-testid="ticket-content"
            className={`${INPUT_CLASS} min-h-[140px] resize-y`}
            placeholder={t("tickets.form.contentPlaceholder")}
            value={content}
            onChange={(event) => setContent(event.target.value)}
          />
        </div>
        <div>
          <label htmlFor="ticket-contact" className="mb-1 block text-xs text-flow-mute">
            {t("tickets.form.contact")}
          </label>
          <input
            id="ticket-contact"
            data-testid="ticket-contact"
            className={INPUT_CLASS}
            maxLength={220}
            value={contact}
            onChange={(event) => setContact(event.target.value)}
          />
          <p className="mt-1 text-[11px] text-flow-mute">{t("tickets.form.contactHint")}</p>
        </div>

        <div className="rounded-xl bg-black/[0.03] p-3">
          <label className="flex items-start gap-2 text-sm text-flow-ink">
            <input
              type="checkbox"
              data-testid="ticket-diagnostics"
              checked={includeDiagnostics}
              onChange={(event) => {
                const checked = event.target.checked;
                setIncludeDiagnostics(checked);
                if (!checked) {
                  setPreview(null);
                  setPreviewText("");
                  setPreviewError("");
                }
              }}
              className="mt-0.5 accent-flow-teal"
            />
            <span>
              <span className="block font-medium">{t("tickets.form.diagnostics")}</span>
              <span className="mt-0.5 block text-[11px] text-flow-mute">{t("tickets.form.diagnosticsHint")}</span>
            </span>
          </label>
          {includeDiagnostics ? (
            <div className="mt-3">
              <div className="flex items-center justify-between gap-2">
                <p className="text-xs font-medium text-flow-ink">{t("tickets.form.previewTitle")}</p>
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={previewLoading}
                  onClick={() => void loadPreview()}
                  testId="ticket-preview"
                >
                  <Eye className="h-3.5 w-3.5" />
                  {previewLoading ? t("tickets.form.previewLoading") : t("tickets.form.preview")}
                </Button>
              </div>
              {previewError ? (
                <p role="alert" className="mt-2 text-xs text-red-700">
                  {previewError}
                </p>
              ) : null}
              {previewText ? (
                <pre
                  data-testid="ticket-diagnostics-preview"
                  className="mt-2 max-h-56 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-white/80 p-2 font-mono text-[11px] text-flow-ink/80"
                >
                  {previewText}
                </pre>
              ) : null}
            </div>
          ) : null}
        </div>

        {error ? (
          <p role="alert" data-testid="ticket-form-error" className="rounded-xl bg-red-50 px-3 py-2 text-xs text-red-700">
            {error}
          </p>
        ) : null}
      </div>

      <div className="mt-4 flex justify-end">
        <Button disabled={busy} onClick={() => void submit()} testId="ticket-submit">
          {busy ? t("tickets.form.submitting") : t("tickets.form.submit")}
        </Button>
      </div>
      {toast}
    </section>
  );
}

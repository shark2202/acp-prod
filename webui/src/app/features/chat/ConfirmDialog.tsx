import { useI18nValue } from "../../Providers";

export function ConfirmDialog({
  title,
  message,
  tone = "default",
  onConfirm,
  onClose,
}: {
  title: string;
  message: string;
  tone?: "default" | "danger";
  onConfirm: () => Promise<void> | void;
  onClose: () => void;
}) {
  const { t } = useI18nValue();
  return (
    <div className="acp-dialog-backdrop" role="presentation" onClick={onClose}>
      <div className="acp-dialog" role="dialog" aria-modal="true" aria-label={title} onClick={(event) => event.stopPropagation()}>
        <h2>{title}</h2>
        <p>{message}</p>
        <div className="acp-dialog-actions">
          <button className="acp-button" type="button" onClick={onClose}>{t("common.cancel")}</button>
          <button
            className={tone === "danger" ? "acp-button danger" : "acp-button primary"}
            type="button"
            onClick={() => void onConfirm()}
          >
            {t("common.confirm")}
          </button>
        </div>
      </div>
    </div>
  );
}

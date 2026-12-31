import type { TrainingPreflight } from "@multica/core/api/training-schemas";
import { useT } from "../i18n";

function formatBytes(bytes: number) {
  return bytes >= 1024 ** 3 ? (bytes / 1024 ** 3).toFixed(1) + " GiB" : Math.ceil(bytes / 1024 ** 2) + " MiB";
}

export function BlockingReasons({ reasons }: { reasons: { code: string; message?: string; count?: number }[] }) {
  const { t } = useT("training");
  return reasons.map(({ code, message, count }) => {
    let label;
    switch (code) {
      case "not_published":
      case "not_verified":
      case "not_approved":
      case "manifest_missing":
      case "classes_missing":
      case "task_type_mismatch":
        label = t($ => $.reasons[code]);
        break;
      default:
        label = message || code;
    }
    return <span key={code} className="block break-words text-caption text-destructive">{label}{count ? ` (×${count})` : ""}</span>;
  });
}

export function TrainingPreflightSummary({ preview }: { preview: TrainingPreflight }) {
  const { t } = useT("training");
  const { estimate, warnings, errors, normalized_recipe: recipe } = preview;
  const { resources, hyperparameters } = recipe;
  const device = resources.device_type === "cpu" ? `CPU × ${resources.cpu_count ?? 4}` : `GPU × ${resources.gpu_count}`;
  return <section className="space-y-2 rounded-lg bg-muted/50 p-3 text-label">
    <div role="status" className="space-y-2">
      <p className="font-medium">{t($ => $.matching_workers, { count: estimate.matching_workers })} · {device}</p>
      <p>{recipe.model_spec} · {recipe.task_type} · {t($ => $.epoch)} {hyperparameters.epochs} · {t($ => $.batch)} {hyperparameters.batch} · {hyperparameters.imgsz} px</p>
      <div className="grid gap-1 text-caption text-muted-foreground sm:grid-cols-2">
        <span>{t($ => $.cpu_count_value, { count: estimate.cpu_count })}</span>
        <span>{t($ => $.gpu_memory_value, { bytes: formatBytes(estimate.gpu_memory_bytes) })}</span>
        <span>{t($ => $.create.disk, { size: formatBytes(estimate.disk_bytes) })}</span>
        <span>{t($ => $.timeout)} · {estimate.timeout_seconds}</span>
      </div>
      {(!estimate.matching_workers || warnings.includes("no_online_worker")) && <p>{t($ => $.no_online_worker)}</p>}
      {warnings.filter(warning => warning !== "no_online_worker").map((warning, i) =>
        <p key={i} className="break-words">{t($ => $.warning)} · {warning}</p>)}
    </div>
    {errors.map((error, i) => <p key={i} role="alert" className="break-words text-destructive">{error}</p>)}
    <details>
      <summary className="cursor-pointer text-caption font-medium">{t($ => $.create.recipe)}</summary>
      <pre className="mt-2 max-h-60 overflow-auto whitespace-pre-wrap break-all text-caption">{JSON.stringify(recipe, null, 2)}</pre>
    </details>
  </section>;
}

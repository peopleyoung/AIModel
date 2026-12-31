import type { TrainingWorkerOnboardingConfig } from "@multica/core/api/training-schemas";
import { useT } from "../i18n";

export function TrainingOfflineReadiness({ config }: { config: TrainingWorkerOnboardingConfig }) {
  const { t } = useT("training");
  return <section aria-label={t($ => $.onboarding_artifact_status)} className="rounded-lg border bg-muted/20 p-3">
    <h3 className="text-caption font-medium">{t($ => $.onboarding_artifact_status)}</h3>
    <dl className="mt-2 grid gap-2 text-caption sm:grid-cols-2">
      <div className="min-w-0"><dt className="text-muted-foreground">{t($ => $.onboarding_offline_images)}</dt><dd>{config.offlineBundlesAvailable ? t($ => $.onboarding_available) : t($ => $.onboarding_unavailable)}</dd></div>
      <div className="min-w-0"><dt className="text-muted-foreground">{t($ => $.onboarding_pretrained_weights)}</dt><dd>{config.pretrainedWeightsAvailable ? t($ => $.onboarding_available) : t($ => $.onboarding_unavailable)}</dd></div>
    </dl>
  </section>;
}

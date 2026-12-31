import { TrainingRecipeSchema, type TrainingRecipe } from "@multica/core/api/training-schemas";
import { Input } from "@multica/ui/components/ui/input";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";

const selectStyle = "block h-9 w-full rounded-md border bg-background px-2 text-body focus-visible:ring-2 focus-visible:ring-ring";
const hyper = TrainingRecipeSchema.shape.hyperparameters.shape;
type Device = "cpu" | "gpu";

function NumberField({ label, value, min, max, step = 1, onChange }: {
  label: string;
  value: number;
  min: number;
  max: number;
  step?: number | "any";
  onChange: (value: number) => void;
}) {
  return <label className="grid min-w-0 gap-1 text-caption">
    {label}
    <Input type="number" min={min} max={max} step={step} required
      value={Number.isFinite(value) ? value : ""}
      aria-invalid={!Number.isFinite(value) || value < min || value > max || (step === 1 && !Number.isInteger(value))}
      onChange={event => onChange(event.currentTarget.valueAsNumber)} />
  </label>;
}

export function TrainingRecipeFields({ recipe, models, recommendation, update, chooseDevice }: {
  recipe: TrainingRecipe;
  models: TrainingRecipe["model_spec"][];
  recommendation: Device;
  update: (recipe: TrainingRecipe) => void;
  chooseDevice: (device: Device) => void;
}) {
  const { t } = useT("training");
  const { hyperparameters: hp, resources, split } = recipe;
  const device = resources.device_type ?? "gpu";
  const settings = (patch: Partial<typeof hp>) => update({ ...recipe, hyperparameters: { ...hp, ...patch } });
  const allocation = (patch: Partial<typeof resources>) => update({ ...recipe, resources: { ...resources, ...patch } });
  return <div className="space-y-4">
    <div className="grid grid-cols-2 gap-3">
      <label className="grid gap-1 text-caption">{t($ => $.model)}
        <select className={selectStyle} value={recipe.model_spec} onChange={event => {
          const model = TrainingRecipeSchema.shape.model_spec.safeParse(event.target.value);
          if (model.success) update({ ...recipe, model_spec: model.data });
        }}>{models.map(model => <option key={model}>{model}</option>)}</select>
      </label>
      <label className="grid gap-1 text-caption">{t($ => $.image_size)}
        <select className={selectStyle} value={hp.imgsz} onChange={event => {
          const size = hyper.imgsz.safeParse(Number(event.target.value));
          if (size.success) settings({ imgsz: size.data });
        }}>{hyper.imgsz.options.map(size => <option key={size.value}>{size.value}</option>)}</select>
      </label>
      <NumberField label={t($ => $.epoch)} value={hp.epochs} min={1} max={300} onChange={epochs => settings({ epochs })} />
      <NumberField label={t($ => $.batch)} value={hp.batch} min={1} max={256} onChange={batch => settings({ batch })} />
    </div>
    <fieldset className="space-y-2 rounded-lg border p-3">
      <legend className="px-1 text-label font-medium">{t($ => $.compute_device)}</legend>
      <div className="grid grid-cols-2 items-end gap-3">
        <div className="grid grid-cols-2 gap-1">
          {(["cpu", "gpu"] as const).map(mode => <Button type="button" key={mode} variant={device === mode ? "brand" : "outline"}
            aria-pressed={device === mode} onClick={() => chooseDevice(mode)}>{mode.toUpperCase()}</Button>)}
        </div>
        {device === "cpu" ?
          <NumberField label={t($ => $.create.cores)} value={resources.cpu_count ?? 4} min={1} max={64} onChange={cpu_count => allocation({ cpu_count })} /> :
          <NumberField label={t($ => $.create.gpus)} value={resources.gpu_count} min={1} max={8} onChange={gpu_count => allocation({ gpu_count })} />}
      </div>
      <p className="text-caption text-muted-foreground">{t($ => $.create.recommend, { device: recommendation.toUpperCase() })}</p>
      {device === "cpu" && <p className="text-caption">{t($ => $.cpu_training_hint)}</p>}
    </fieldset>
    <details>
      <summary className="cursor-pointer py-1 text-label font-medium">{t($ => $.create.advanced)}</summary>
      <div className="mt-2 grid grid-cols-2 gap-3">
        <label className="grid gap-1 text-caption">{t($ => $.create.optimizer)}
          <select className={selectStyle} value={hp.optimizer} onChange={event => {
            const option = hyper.optimizer.safeParse(event.target.value);
            if (option.success) settings({ optimizer: option.data });
          }}>{hyper.optimizer.options.map(name => <option key={name}>{name}</option>)}</select>
        </label>
        <NumberField label={t($ => $.create.seed)} value={hp.seed} min={0} max={2147483647} onChange={seed =>
          update({ ...recipe, split: { ...split, seed }, hyperparameters: { ...hp, seed } })} />
        <NumberField label={t($ => $.learning_rate)} value={hp.lr0 ?? 0.01} min={0.000001} max={1} step="any" onChange={lr0 => settings({ lr0 })} />
        <NumberField label={t($ => $.workers)} value={hp.workers ?? 4} min={0} max={16} onChange={workers => settings({ workers })} />
        <NumberField label={t($ => $.timeout)} value={resources.timeout_seconds} min={60} max={604800} onChange={timeout_seconds => allocation({ timeout_seconds })} />
        {(["train", "val", "test"] as const).map(key => <NumberField key={key} label={t($ => $.create[key])}
          value={split[key]} min={0} max={1} step="any" onChange={value => update({ ...recipe, split: { ...split, [key]: value } })} />)}
        <p className="col-span-2 text-caption text-muted-foreground">{t($ => $.create.split)}</p>
      </div>
    </details>
  </div>;
}

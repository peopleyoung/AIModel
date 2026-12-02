"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import {
  trainingMonitorKinds, trainingMonitoringOptions, trainingProcessKeys,
  type TrainingDeployment, type TrainingMonitorInput, type TrainingMonitorKind, type TrainingMonitoring,
} from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useLocale, useT } from "../i18n";

export function TrainingMonitor({ item, disabled }: { item: TrainingDeployment; disabled: boolean }) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const [open, setOpen] = useState(false);
  const [editing, setEditing] = useState(false);
  const { workspaceId, processId, modelVersionId, target } = item.plan;
  const options = trainingMonitoringOptions(workspaceId, processId, item.id);
  const client = useQueryClient();
  const query = useQuery({ ...options, enabled: open });
  const update = useMutation({
    mutationFn: (input: TrainingMonitorInput | "observe") => api.trainingDeploymentMonitoring(workspaceId, processId, item.id, input),
    onSuccess: async data => {
      setEditing(false);
      client.setQueryData(options.queryKey, data);
      await client.invalidateQueries({ queryKey: trainingProcessKeys.all(workspaceId) });
    },
  });
  const data = query.data;
  const events = data?.events.filter(event => event.modelVersionId === modelVersionId && event.externalId === item.externalId &&
    event.environment === target?.environment && event.service === target?.service);
  const busy = disabled || query.isFetching || update.isPending;
  return <section className="grid min-w-0 gap-2" aria-label={t($ => $.monitor.title)}>
    <Button type="button" size="sm" variant="outline" className="w-fit" aria-expanded={open}
      onClick={() => setOpen(value => !value)}>{t($ => $.monitor.title)}</Button>
    {open && <>
      {query.isPending && <p role="status">{t($ => $.loading)}</p>}
      {query.isError && <div role="alert">
        <p>{t($ => $.monitor.error)}</p>
        <Button type="button" size="sm" variant="outline" onClick={() => { void query.refetch(); }}>{t($ => $.retry)}</Button>
      </div>}
      {data && <>
        <p role="status">{t($ => $.monitor.states[data.state])}</p>
        {data.state !== "historical_deployment" && <dl className="grid gap-1 text-caption">
          {trainingMonitorKinds.map(kind => <div className="flex flex-wrap gap-2" key={kind}>
            <dt>{t($ => $.monitor.kinds[kind])}</dt>
            <dd>{data.rules[kind] ? thresholdText(kind, data.rules[kind]) : t($ => $.monitor.unconfigured)}</dd>
          </div>)}
        </dl>}
        <div className="flex flex-wrap gap-2">
          {data.canConfigure && <Button type="button" size="sm" variant="outline" aria-expanded={editing}
            disabled={busy} onClick={() => setEditing(value => !value)}>{t($ => $.monitor.configure)}</Button>}
          {data.canPoll && <Button type="button" size="sm" variant="outline" disabled={busy} aria-busy={update.isPending}
            onClick={() => update.mutate("observe")}>{t($ => $.monitor.observe)}</Button>}
        </div>
        {update.isError && <p role="alert">{t($ => $.monitor.error)}</p>}
        {editing && data.canConfigure && <MonitorThresholds key={data.revision} data={data} busy={busy} save={input => update.mutate(input)} />}
        {events && events.length > 0 && <ul className="grid min-w-0 gap-2">
          {events.map(event => <li key={event.id} className="grid min-w-0 gap-1 rounded-md border p-2">
            <p>{t($ => $.monitor.kinds[event.kind])} · {event.value} · {t($ => $.monitor.dispositions[event.disposition])}</p>
            {event.kind === "drift" && event.disposition === "alert" && <p>{t($ => $.monitor.drift_alert)}</p>}
            <p className="text-caption">
              <time dateTime={event.observedAt}>{new Date(event.observedAt).toLocaleString(locale)}</time>
            </p>
            <p className="break-all text-caption">{t($ => $.monitor.evidence, { reference: event.evidence })}</p>
            {event.pauseId && <p className="break-all text-caption">{t($ => $.monitor.pause_id, { id: event.pauseId })}</p>}
          </li>)}
        </ul>}
      </>}
    </>}
  </section>;
}

function thresholdText(kind: TrainingMonitorKind, value?: { alert: number; recover: number }) {
  if (!value) return "";
  return kind === "resources" || kind === "drift" ? `≥ ${value.alert} / ≤ ${value.recover}` : `≤ ${value.alert} / ≥ ${value.recover}`;
}

function MonitorThresholds({ data, busy, save }: {
  data: TrainingMonitoring; busy: boolean; save: (input: TrainingMonitorInput) => void;
}) {
  const { t } = useT("ontology");
  const [draft, setDraft] = useState(() => {
    const fields = (kind: TrainingMonitorKind) => ({
      alert: data.rules[kind]?.alert.toString() ?? "",
      recover: data.rules[kind]?.recover.toString() ?? "",
    });
    return { health: fields("health"), resources: fields("resources"), drift: fields("drift"), quality: fields("quality") };
  });
  const rules: TrainingMonitorInput["rules"] = {};
  let valid = true;
  for (const kind of trainingMonitorKinds) {
    const { alert, recover } = draft[kind];
    if (!alert && !recover) continue;
    const a = Number(alert);
    const r = Number(recover);
    const highIsBad = kind === "resources" || kind === "drift";
    if (!alert || !recover || !(a >= 0 && a <= 100 && r >= 0 && r <= 100) || !(highIsBad ? r < a : r > a)) {
      valid = false;
    } else {
      rules[kind] = { alert: a, recover: r };
    }
  }
  return <form className="grid min-w-0 gap-2" onSubmit={event => {
    event.preventDefault();
    if (!busy && valid && Object.keys(rules).length > 0) save({ expectedRevision: data.revision, rules });
  }}>
    <p className="text-caption">{t($ => $.monitor.threshold_help)}</p>
    {trainingMonitorKinds.map(kind => <fieldset key={kind} className="grid min-w-0 gap-2 sm:grid-cols-2" disabled={busy}>
      <legend>{t($ => $.monitor.kinds[kind])}</legend>
      {(["alert", "recover"] as const).map(field => <label key={field} className="grid gap-1">
        {t($ => $.monitor[field])}
        <Input type="number" min={0} max={100} step="any" value={draft[kind][field]}
          onChange={event => {
            const value = event.currentTarget.value;
            setDraft(previous => ({ ...previous, [kind]: { ...previous[kind], [field]: value } }));
          }} />
      </label>)}
    </fieldset>)}
    <Button type="submit" size="sm" className="w-fit" disabled={busy || !valid || Object.keys(rules).length === 0}>
      {t($ => $.monitor.save)}
    </Button>
  </form>;
}

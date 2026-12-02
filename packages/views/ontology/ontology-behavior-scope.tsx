"use client";

import type { OntologyExecutionPolicy, OntologyRoleConsumer } from "@multica/core/ontology";
import { useT } from "../i18n";

export function OntologyBehaviorScope({ execution, available, elements = [] }: { execution: OntologyExecutionPolicy | null | undefined; available: boolean; elements?: OntologyRoleConsumer["elements"] }) {
  const { t } = useT("ontology");
  return <section aria-label={t($ => $.behavior.title)} className="grid min-w-0 gap-2 rounded-md border p-3 text-caption">
    <h4 className="font-medium">{t($ => $.behavior.title)}</h4>
    <p>{t($ => $.behavior.restrictions)}</p>
    {!execution?.compatible ? <p>{t($ => $.behavior.unknown)}</p> : <>
      <ul className="grid gap-2">{execution.behaviors.map(b => <li key={b.behaviorId} className="min-w-0 break-all">
        <span className="font-medium">{elements.find(e => e.id === b.behaviorId)?.label || elements.find(e => e.id === b.behaviorId)?.name || b.behaviorId}</span><p>{!available ? t($ => $.behavior.binding_unavailable) : b.executable ? t($ => $.behavior.readonly) : t($ => $.behavior.reasons[b.blockedReason || "unknown"])}</p>
        {b.connectorVersion && <code>{b.connectorVersion}</code>}
      </li>)}</ul>
      <details><summary className="cursor-pointer">{t($ => $.behavior.contract)}</summary>
        <p className="mt-2">{t($ => $.behavior.conversion)}</p>
        <p>{t($ => $.behavior.prerequisites)}</p>
        <p>{t($ => $.behavior.replay)}</p>
        <p>{t($ => $.behavior.write_gap)}</p>
        {execution.connectors.map(c => <p key={c.version} className="break-all"><code>{c.version}</code></p>)}
      </details>
    </>}
  </section>;
}

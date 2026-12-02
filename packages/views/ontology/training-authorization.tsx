"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { trainingAuthorizationOptions, trainingProcessKeys, type TrainingAuthorization } from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@multica/ui/components/ui/dialog";
import { useLocale, useT } from "../i18n";
import { useOperationToken } from "./use-operation-token";

export function TrainingAuthorizationPanel({ wsId, processId }: { wsId: string; processId: string }) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const query = useQuery(trainingAuthorizationOptions(wsId, processId));
  if (query.isPending) return <p role="status">{t($ => $.loading)}</p>;
  if (query.isError) return <section role="alert">
    <p>{t($ => $.authorization.error)}</p>
    <Button size="sm" variant="outline" onClick={() => { void query.refetch(); }}>{t($ => $.retry)}</Button>
  </section>;
  const data = query.data;
  return <section aria-label={t($ => $.authorization.title)} className="grid min-w-0 gap-2 rounded-md border p-3">
    <h4 className="text-heading-sm">{t($ => $.authorization.title)}</h4>
    <p role="status">{t($ => $.authorization.states[data.state])}</p>
    <p className="text-caption">{t($ => $.dataset.title)} · {t($ => $.dataset.states[data.g2State])}</p>
    {data.scope && <details>
      <summary>{t($ => $.authorization.inputs)}</summary>
      <AuthorizationScope data={data.scope} digest={data.scopeDigest} />
    </details>}
    {(data.canAuthorize || data.canRevoke) && <AuthorizationDialog key={data.scopeDigest} data={data} busy={query.isFetching} />}
    {data.history.length > 0 && <details>
      <summary>{t($ => $.authorization.history)}</summary>
      <ul className="grid gap-2">
        {data.history.map(item => <li key={item.id} className="break-words">
          <p>{item.actorId} · {new Date(item.createdAt).toLocaleString(locale)} · {item.reason}</p>
          {item.revokedAt && (item.revokedBy
            ? <p>{t($ => $.authorization.states.revoked)} · {item.revokedBy} · {new Date(item.revokedAt).toLocaleString(locale)} · {item.revocationReason}</p>
            : <p>{t($ => $.authorization.states.invalidated)} · {new Date(item.revokedAt).toLocaleString(locale)}</p>)}
          <details>
            <summary>{t($ => $.authorization.inputs)}</summary>
            <AuthorizationScope data={item.scope} digest={item.scopeDigest} />
          </details>
        </li>)}
      </ul>
    </details>}
  </section>;
}

function AuthorizationScope({ data, digest }: { data: NonNullable<TrainingAuthorization["scope"]>; digest: string }) {
  const { t } = useT("ontology");
  return <div className="grid min-w-0 gap-2 text-caption">
    <p className="break-all">{t($ => $.authorization.scope)} · {digest}</p>
    <p className="break-all">{t($ => $.dataset.title)} · {data.datasetDigest}</p>
    <ul className="grid min-w-0 gap-2">
      {data.inputs.map(input => <li key={input.role} className="min-w-0 break-all">
        <p>{t($ => $.dataset.roles[input.role])} · {input.versionId}</p>
        <p>{t($ => $.dataset.manifest)} · {input.manifestDigest || t($ => $.unknown)}</p>
        <ul className="max-h-44 overflow-auto">
          {input.files.map(file => <li key={file.path}>{file.path} · {file.sha256 || t($ => $.unknown)}</li>)}
        </ul>
      </li>)}
    </ul>
  </div>;
}

function AuthorizationDialog({ data, busy }: { data: TrainingAuthorization; busy: boolean }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const token = useOperationToken();
  const [open, setOpen] = useState(false);
  const [reason, setReason] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const action = data.canRevoke ? "revoke" : "authorize";
  const title = t($ => $.authorization[action]);
  const save = useMutation({
    mutationFn: () => {
      const body = { action, scopeDigest: data.scopeDigest, reason: reason.trim(), confirmed } as const;
      return api.trainingInputAuthorization(data.workspaceId, data.processId, { ...body, clientToken: token(body) });
    },
    onSuccess: result => {
      client.setQueryData(trainingAuthorizationOptions(data.workspaceId, data.processId).queryKey, result);
      void client.invalidateQueries({ queryKey: trainingProcessKeys.all(data.workspaceId) });
      setOpen(false);
      setReason("");
      setConfirmed(false);
    },
  });
  return <Dialog open={open} onOpenChange={setOpen}>
    <DialogTrigger render={<Button type="button" size="sm" variant="outline" className="justify-self-start" disabled={busy} />}>{title}</DialogTrigger>
    <DialogContent>
      <DialogHeader><DialogTitle>{title}</DialogTitle><DialogDescription>{t($ => $.authorization.purpose)}</DialogDescription></DialogHeader>
      <div className="grid max-h-[50vh] min-w-0 gap-2 overflow-auto">
        {data.scope && <AuthorizationScope data={data.scope} digest={data.scopeDigest} />}
        <label className="grid gap-1">{t($ => $.training.reason)}<textarea maxLength={2000} rows={2} className="rounded-md border bg-background p-2" value={reason} onChange={e => setReason(e.target.value)} /></label>
        <label className="flex items-center gap-2"><input type="checkbox" checked={confirmed} onChange={e => setConfirmed(e.target.checked)} />{t($ => $.authorization.confirm)}</label>
        {save.isError && <p role="alert">{t($ => $.authorization.error)}</p>}
      </div>
      <DialogFooter>
        <DialogClose render={<Button type="button" variant="outline" />}>{t($ => $.cancel)}</DialogClose>
        <Button type="button" disabled={busy || save.isPending || !confirmed || reason.trim().length < 10} aria-busy={save.isPending} onClick={() => save.mutate()}>{title}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>;
}

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "./index";
import { trainingKeys, trainingWorkerOnboardingsOptions } from "./training-queries";
import type { TrainingConfirmInput, TrainingProposalInput, TrainingRecipe, TrainingWorkerOnboardingInput, TrainingWorkerRegistration } from "./training-schemas";

export function useTrainingJobAction(wsId: string, jobId: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: ({ action, ...input }: TrainingConfirmInput & { action: "confirm" | "dismiss" | "cancel" }) => api.trainingJobAction(wsId, jobId, action, input),
    onSuccess: async job => { client.setQueryData(trainingKeys.detail(wsId, job.id), job); await client.invalidateQueries({ queryKey: trainingKeys.jobs(wsId) }); } });
}
export function useTrainingCancelDecision(wsId: string, jobId: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (input: { proposalId: string; action: "confirm" | "reject"; version: number }) => api.decideTrainingCancellation(wsId, jobId, input.proposalId, input.action, input.version),
    onSuccess: async job => { client.setQueryData(trainingKeys.detail(wsId, job.id), job); await client.invalidateQueries({ queryKey: trainingKeys.jobs(wsId) }); } });
}
export function useTrainingPreflight(wsId: string) {
  return useMutation({ mutationFn: (recipe: TrainingRecipe) => api.trainingPreflight(wsId, recipe) });
}
export type TrainingSubmission = {
  intent: "save" | "queue";
  input: Omit<TrainingProposalInput, "auto_queue">;
};

export function useSubmitTraining(wsId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async ({ intent, input }: TrainingSubmission) => {
      const proposal = await api.createTrainingProposal(wsId, input);
      client.setQueryData(trainingKeys.detail(wsId, proposal.id), proposal);
      // A replay after a lost confirm response may already be queued or running.
      if (intent === "save" || proposal.status !== "proposed") return proposal;
      return api.trainingJobAction(wsId, proposal.id, "confirm", {
        version: proposal.version, recipe_digest: proposal.recipe_digest,
      });
    },
    onSuccess: job => { client.setQueryData(trainingKeys.detail(wsId, job.id), job); },
    // A failed confirmation still leaves a proposal visible to Chat and the list.
    onSettled: () => client.invalidateQueries({ queryKey: trainingKeys.jobs(wsId) }),
  });
}

export function useCreateDatasetTraining(wsId: string, assetId: string, versionId: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (input: TrainingProposalInput) => api.createDatasetTraining(wsId, assetId, versionId, input), onSuccess: job => {
    client.setQueryData(trainingKeys.detail(wsId, job.id), job);
    return client.invalidateQueries({ queryKey: trainingKeys.jobs(wsId) });
  } });
}
export function useTrainingWorkerAction(wsId: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (input: { workerId: string; action: "drain" | "resume" | "revoke" }) => api.trainingWorkerAction(wsId, input.workerId, input.action), onSuccess: () => client.invalidateQueries({ queryKey: trainingKeys.workers(wsId) }) });
}
export function useCreateTrainingWorkerOnboarding(wsId: string) {
  const client = useQueryClient();
  return useMutation({
    gcTime: 0,
    mutationFn: ({ input, signal }: { input: TrainingWorkerOnboardingInput; signal?: AbortSignal }) => api.createTrainingWorkerOnboarding(wsId, input, signal),
    onSuccess: async onboarding => {
      const status = { ...onboarding };
      delete status.installCommand;
      client.setQueryData(trainingKeys.onboarding(wsId, onboarding.id), status);
      await Promise.all([
        client.invalidateQueries({ queryKey: trainingKeys.onboardings(wsId), exact: true }),
        client.invalidateQueries({ queryKey: trainingKeys.workers(wsId) }),
      ]);
    },
  });
}
export function useDeleteTrainingWorkerOnboarding(wsId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.deleteTrainingWorkerOnboarding(wsId, id),
    onSuccess: (_, id) => {
      const { queryKey } = trainingWorkerOnboardingsOptions(wsId);
      client.removeQueries({ queryKey: trainingKeys.onboarding(wsId, id), exact: true });
      client.setQueryData(queryKey, history => history && ({
        ...history, items: history.items.filter(item => item.id !== id),
      }));
      void client.invalidateQueries({ queryKey, exact: true });
    },
  });
}
export function useCancelTrainingWorkerOnboarding(wsId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (onboardingId: string) => api.cancelTrainingWorkerOnboarding(wsId, onboardingId),
    onSuccess: async onboarding => {
      client.setQueryData(trainingKeys.onboarding(wsId, onboarding.id), onboarding);
      await Promise.all([
        client.invalidateQueries({ queryKey: trainingKeys.onboardings(wsId), exact: true }),
        client.invalidateQueries({ queryKey: trainingKeys.workers(wsId) }),
      ]);
    },
  });
}
// Mutation results deliberately exclude plaintext credentials. The caller owns
// their short-lived display, and closing the dialog destroys that state.
export function useTrainingWorkerCredential(wsId: string, show: (token: string) => void) {
  const client = useQueryClient();
  return useMutation({ gcTime: 0, mutationFn: async (input: TrainingWorkerRegistration | { workerId: string }) => {
    const credential = "workerId" in input ? await api.rotateTrainingWorkerToken(wsId, input.workerId) : await api.registerTrainingWorker(wsId, input);
    show(credential.token);
    return credential.worker;
  }, onSuccess: () => client.invalidateQueries({ queryKey: trainingKeys.workers(wsId) }) });
}

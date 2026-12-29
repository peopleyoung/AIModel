import { safeRandomUUID } from "@multica/core/annotations";
import type { TrainingSubmission } from "@multica/core/api/training-mutations";

type Fields = Omit<TrainingSubmission["input"], "operation_id">;

export function trainingOperation(
  previous: TrainingSubmission | null,
  intent: TrainingSubmission["intent"],
  fields: Fields,
): TrainingSubmission {
  const prior = previous?.input;
  if (previous?.intent === intent && prior &&
      prior.title === fields.title && prior.issue_id === fields.issue_id &&
      prior.chat_session_id === fields.chat_session_id &&
      JSON.stringify(prior.recipe) === JSON.stringify(fields.recipe)) return previous;
  return { intent, input: { ...fields, operation_id: safeRandomUUID() } };
}

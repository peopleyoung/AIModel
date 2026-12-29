// @vitest-environment node
import { expect, it } from "vitest";
import { defaultTrainingRecipe } from "@multica/core/api/training-schemas";
import { trainingOperation } from "./training-operation";

it("reuses only an identical retry and rotates on any change to the request or intent", () => {
  const recipe = defaultTrainingRecipe("00000000-0000-4000-8000-000000000001");
  const fields = { recipe, title: "Trial" };
  const first = trainingOperation(null, "save", fields);
  expect(trainingOperation(first, "save", structuredClone(fields)).input.operation_id).toBe(first.input.operation_id);
  for (const patch of [{ title: "Trial 2" }, { issue_id: "issue" }, { chat_session_id: "chat" },
    { recipe: { ...recipe, pretrained: false } }]) {
    const edited = trainingOperation(first, "save", { ...fields, ...patch });
    expect(edited.input.operation_id).not.toBe(first.input.operation_id);
    expect(trainingOperation(edited, "save", fields).input.operation_id).not.toBe(first.input.operation_id);
  }
  expect(trainingOperation(first, "queue", fields).input.operation_id).not.toBe(first.input.operation_id);
});

import { useRef } from "react";
import { createSafeId } from "@multica/core/utils";

// Preserve operation identity after a lost response; changed parameters get a new one.
export function useOperationToken() {
  const operation = useRef<{ key: string; token: string } | null>(null);
  return (body: unknown) => {
    const key = JSON.stringify(body);
    if (operation.current?.key !== key) operation.current = { key, token: createSafeId() };
    return operation.current.token;
  };
}

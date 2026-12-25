export type TrainingWorkerAuthMode = "password" | "privateKey";

export interface TrainingWorkerOnboardingFormValues {
  targetHost: string;
  targetPort: string;
  sshUser: string;
  authMode: TrainingWorkerAuthMode;
  password: string;
  privateKey: string;
  nodeName: string;
}

export interface TrainingWorkerOnboardingFormErrors {
  targetHost?: "required" | "private-only";
  targetPort?: true;
  sshUser?: true;
  sshCredential?: true;
  nodeName?: true;
}

function isPrivateIPv4(host: string) {
  if (!/^(?:0|[1-9]\d{0,2})(?:\.(?:0|[1-9]\d{0,2})){3}$/.test(host)) return false;
  const parts = host.split(".").map(Number);
  if (parts.some(part => !Number.isInteger(part) || part < 0 || part > 255)) return false;
  const [first = -1, second = -1] = parts;
  return first === 10 || (first === 172 && second >= 16 && second <= 31) || (first === 192 && second === 168);
}

export function validateTrainingWorkerOnboardingForm(values: TrainingWorkerOnboardingFormValues): TrainingWorkerOnboardingFormErrors {
  const errors: TrainingWorkerOnboardingFormErrors = {};
  const targetHost = values.targetHost.trim();
  if (!targetHost) errors.targetHost = "required";
  else if (!isPrivateIPv4(targetHost)) errors.targetHost = "private-only";

  const targetPort = Number(values.targetPort);
  if (!Number.isInteger(targetPort) || targetPort < 1 || targetPort > 65535) errors.targetPort = true;
  if (!values.sshUser.trim()) errors.sshUser = true;
  if (values.authMode === "password" ? !values.password : !values.privateKey.trim()) errors.sshCredential = true;
  if (new TextEncoder().encode(values.nodeName.trim()).length > 120) errors.nodeName = true;
  return errors;
}

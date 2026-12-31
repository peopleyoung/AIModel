import { describe, expect, it } from "vitest";
import { validateTrainingWorkerOnboardingForm } from "./training-worker-onboarding-form";

const validPasswordForm = {
  targetHost: "10.0.0.42",
  targetPort: "22",
  sshUser: "ubuntu",
  authMode: "password" as const,
  password: "temporary-secret",
  privateKey: "",
  nodeName: "",
};

describe("training worker onboarding form validation", () => {
  it("accepts an internal IPv4 address with a valid password login", () => {
    expect(validateTrainingWorkerOnboardingForm(validPasswordForm)).toEqual({});
  });

  it.each(["", "example.com", "8.8.8.8", "127.0.0.1", "169.254.169.254", "100.100.100.200", "172.15.0.1", "172.32.0.1", "192.167.1.1", "192.169.1.1", "010.0.0.1", "172.016.0.1", "192.168.001.1", "10.00.0.1", "::1", "fe80::1", "fd12::1", "fc00::1", "0fc0::1", "[fd12::1]"]) (
    "rejects unsafe or non-IP host %s",
    targetHost => {
      expect(validateTrainingWorkerOnboardingForm({ ...validPasswordForm, targetHost }).targetHost).toBeDefined();
    },
  );

  it.each(["10.0.0.42", "172.16.0.1", "172.31.255.254", "192.168.1.2"]) ("accepts default private IPv4 host %s", targetHost => {
    expect(validateTrainingWorkerOnboardingForm({ ...validPasswordForm, targetHost })).toEqual({});
  });

  it.each(["0", "65536", "22.5", "not-a-port"]) ("rejects invalid SSH port %s", targetPort => {
    expect(validateTrainingWorkerOnboardingForm({ ...validPasswordForm, targetPort }).targetPort).toBe(true);
  });

  it("requires only the credential selected by the authentication method", () => {
    expect(validateTrainingWorkerOnboardingForm({ ...validPasswordForm, password: "" }).sshCredential).toBe(true);
    expect(validateTrainingWorkerOnboardingForm({ ...validPasswordForm, authMode: "privateKey", password: "temporary-secret", privateKey: "" }).sshCredential).toBe(true);
    expect(validateTrainingWorkerOnboardingForm({ ...validPasswordForm, authMode: "privateKey", password: "", privateKey: "-----BEGIN PRIVATE KEY-----" })).toEqual({});
  });

  it("enforces the backend display-name limit", () => {
    expect(validateTrainingWorkerOnboardingForm({ ...validPasswordForm, nodeName: "n".repeat(121) }).nodeName).toBe(true);
    expect(validateTrainingWorkerOnboardingForm({ ...validPasswordForm, nodeName: "中".repeat(40) }).nodeName).toBeUndefined();
    expect(validateTrainingWorkerOnboardingForm({ ...validPasswordForm, nodeName: "中".repeat(41) }).nodeName).toBe(true);
  });
});

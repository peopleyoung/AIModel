import type { TrainingRecipe, TrainingWorker } from "@multica/core/api/training-schemas";

export function isOnline(worker: TrainingWorker, now: number) {
  const age = now - Date.parse(worker.last_heartbeat_at ?? "");
  return worker.state === "active" && age >= -60_000 && age < 60_000;
}

export function capacity(workers: TrainingWorker[], now: number) {
  const result = { online: 0, cpus: 0, gpus: 0, used: 0, slots: 0 };
  for (const worker of workers) {
    if (!isOnline(worker, now)) continue;
    result.online++;
    result.cpus += worker.hardware.cpu_count;
    result.gpus += worker.gpu_count;
    result.used += worker.active_jobs;
    result.slots += worker.max_parallel_jobs;
  }
  return result;
}

export function recommendedDevice(workers: TrainingWorker[], model: TrainingRecipe["model_spec"], now: number) {
  // Mirrors trainingMinMemory for a single GPU. Preflight decides actual eligibility.
  const minimum = (model.endsWith("l") ? 16 : model.endsWith("m") ? 12 : 8) * 1024 ** 3;
  const available = workers.some(worker => {
    const { hardware } = worker;
    return isOnline(worker, now) && worker.active_jobs < worker.max_parallel_jobs &&
      hardware.compute_type !== "cpu" && hardware.gpus.some(gpu =>
        hardware.available_indices.includes(gpu.index) && gpu.free_memory_bytes >= minimum,
      );
  });
  return available ? "gpu" : "cpu";
}

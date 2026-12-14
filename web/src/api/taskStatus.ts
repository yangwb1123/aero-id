// Root task states from the existing HTTP/domain families, not step states,
// transition proofs, current authorization or remote-completion receipts.
const taskStatuses = {
  job_id: [
    "pending",
    "running",
    "completed",
    "partially_completed",
    "failed",
    "unknown",
  ],
  operation_id: [
    "requested",
    "running",
    "waiting",
    "unknown",
    "partially_completed",
    "completed",
    "failed",
    "compensating",
  ],
};

export function isCanonicalTaskID(value: unknown): value is string {
  return (
    typeof value === "string" &&
    value.length === 36 &&
    /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(value) &&
    value !== "00000000-0000-0000-0000-000000000000"
  );
}

export function isTaskStatus(
  value: unknown,
  field: "job_id" | "operation_id",
): value is string {
  return typeof value === "string" && taskStatuses[field].includes(value);
}

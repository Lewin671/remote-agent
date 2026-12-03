export const RELAY_EPOCH_HEADER = "Remote-Agent-Relay-Epoch";
// Browser-internal retries are opaque. The frozen body epoch and relay decision
// record, rather than a fetch-call count, make NotForwarded usable evidence.
export const relayFetch: typeof globalThis.fetch = async (input, init) => {
  return globalThis.fetch(input, { ...init, redirect: "error" });
};

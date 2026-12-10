const prowlEnvironment = new Set([
  "HYAKKI_PROWL_RUN_CAPABILITY_FILE",
  "HYAKKI_PROWL_SANDBOX_WORKER",
  "HYAKKI_PROWL_SANDBOX_REQUIRED",
  "HYAKKI_PROWL_SANDBOX_WORKSPACE",
  "HYAKKI_PROWL_SANDBOX_WORKSPACE_FILE",
]);

export const withoutProwlCapability = (environment: NodeJS.ProcessEnv): NodeJS.ProcessEnv =>
  Object.fromEntries(
    Object.entries(environment).filter(([key]) => !prowlEnvironment.has(key.toUpperCase())),
  );

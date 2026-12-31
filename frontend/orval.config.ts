import { defineConfig } from "orval";

export default defineConfig({
  scanorama: {
    input: "../docs/swagger/swagger.json",
    output: {
      target: "src/api/generated.ts",
      mode: "single",
      // Plain functions that hand every request to request() in client.ts.
      // With a mutator set, the output doesn't use axios.
      client: "axios-functions",
      urlEncodeParameters: true,
      override: {
        mutator: { path: "src/api/client.ts", name: "request" },
        enumGenerationType: "union",
      },
    },
  },
});

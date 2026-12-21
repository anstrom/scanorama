import { QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { router } from "./router";
import { WsProvider } from "./lib/use-ws";
import { createQueryClient } from "./api/query-client";

const queryClient = createQueryClient();

export default function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <WsProvider>
        <RouterProvider router={router} />
      </WsProvider>
    </QueryClientProvider>
  );
}

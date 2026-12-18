import { RouterProvider } from "react-router-dom";
import { AppProviders } from "./Providers";
import { router } from "./router";
import { useBootstrap } from "./useBootstrap";

export function App() {
  useBootstrap();
  return (
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>
  );
}

import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "@/shared/styles.css";
import { loadLocale } from "@/shared/i18n";
import { WitPage } from "./WitPage";

// The page's language first: its messages load before the first render (shared/i18n.ts).
void loadLocale().then(() =>
  // biome-ignore lint/style/noNonNullAssertion: wit.html always has #root
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <WitPage />
    </StrictMode>,
  ),
);

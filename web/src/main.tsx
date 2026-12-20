import React from "react";
import ReactDOM from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import App from "./App";
import { LocaleProvider } from "./i18n";
import { InstanceScopeProvider } from "./hooks/useInstanceScope";
import "./styles/index.css";

ReactDOM.createRoot(document.getElementById("root") as HTMLElement).render(
  <React.StrictMode>
    <BrowserRouter>
      <LocaleProvider>
        <InstanceScopeProvider>
          <App />
        </InstanceScopeProvider>
      </LocaleProvider>
    </BrowserRouter>
  </React.StrictMode>,
);

import { createApp } from "vue";
import { createPinia } from "pinia";
import App from "./App.vue";
import router from "./router";
import { useAuthStore } from "./stores/auth";
import { useConnectionStore } from "./stores/connection";
import { useEventsStore } from "./stores/events";
import { setUnauthorizedHandler } from "./lib/api";
import "./styles.css";

async function boot(): Promise<void> {
  const app = createApp(App);
  const pinia = createPinia();
  app.use(pinia);

  const auth = useAuthStore(pinia);
  const connection = useConnectionStore(pinia);
  const events = useEventsStore(pinia);
  events.init();

  setUnauthorizedHandler(() => {
    connection.stop();
    auth.handleUnauthorized();
    void router.push({ name: "connect" });
  });

  await auth.restore();

  app.use(router);
  await router.isReady();
  app.mount("#app");
}

void boot();

import "@mantine/core/styles.css";

import { ConfigurationPage } from "../configuration";
import type { SpendConfigurationView } from "../schema";
import { mount } from "./mount";

function mountConfiguration(configuration: SpendConfigurationView): void {
  mount(<ConfigurationPage configuration={configuration} loading={false} error={null} />);
}

declare global {
  interface Window {
    configuration: { mountConfiguration: typeof mountConfiguration };
  }
}
window.configuration = { mountConfiguration };

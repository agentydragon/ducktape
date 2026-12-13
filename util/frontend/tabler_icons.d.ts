// Keep the React import inside this global declaration. A top-level import would turn
// the declaration into an augmentation of an untyped module. See README.md for usage.
declare module "@tabler/icons-react/dist/esm/icons/*.mjs" {
  import type { FC, SVGProps } from "react";

  const Icon: FC<SVGProps<SVGSVGElement> & { size?: number | string; stroke?: number | string }>;
  export default Icon;
}

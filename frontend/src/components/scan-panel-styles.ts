/** The drawer a scan's details and a Smart Scan run open in. */
export const SCAN_PANEL_CLASS =
  "fixed top-0 right-0 bottom-0 z-50 w-full max-w-120 bg-surface border-l border-border " +
  "flex flex-col overflow-hidden shadow-xl";

/**
 * The host panel is max-w-105 (420px) wide and the scan drawer 480px: dock left
 * of it only from lg (1024px), where both fit; narrower windows keep the overlay.
 */
export const BESIDE_HOST_PANEL_CLASS = "lg:right-105 lg:border-r";

/** Where BESIDE_HOST_PANEL_CLASS docks the drawer; elsewhere it covers the host panel. */
export const BESIDE_HOST_PANEL_QUERY = "(min-width: 64rem)";

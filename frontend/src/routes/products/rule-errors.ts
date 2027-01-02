import { ApiError } from "../../api/errors";

/** Why this person can preview changes but not save them, if so. */
export function ruleSaveNotice({ failed, canSave, allowed }: { failed: boolean; canSave?: boolean; allowed: boolean }) {
  return failed ? "Could not refresh the rules. Reload before saving."
    : canSave ? undefined
    : allowed ? "Saving rules is turned off on this server."
    : "Your role can preview changes. Only an administrator can save them.";
}

export function ruleError(error: unknown) {
  if (error instanceof ApiError) {
    switch (error.status) {
      case 400: return error.message || "Check your input and try again.";
      case 401: return "Your session expired. Sign in again to continue.";
      case 403: return "This action is unavailable. Check your access and the server settings.";
      case 404: return "This host is no longer available.";
      case 409: return "The rules or affected hosts changed, the preview expired, or rollback is unavailable. Review the current rules and preview again.";
      case 413: return "This request is too large. Shorten the text and try again.";
      case 429: return "Too many previews. Wait a few minutes and try again.";
      case 503: return "The server can’t load rules or inventory right now. Try again later.";
    }
    if (error.status >= 500) return "A server error stopped the request. Try again later.";
  }
  return "Could not reach the server. Check your connection and try again.";
}

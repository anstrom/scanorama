import { charCount } from "./utils";

/** The server's limit on the name of a new or cloned profile: its ID is made from the name. */
export const MAX_NEW_PROFILE_NAME = 100;

const COPY_SUFFIX = " (copy)";

/** The name suggested for a copy of a profile, with the source's name shortened to fit the limit. */
export function copyName(source: string): string {
  const room = MAX_NEW_PROFILE_NAME - charCount(COPY_SUFFIX);
  // By code points, as the limit counts them: a cut never splits a character.
  return [...source].slice(0, room).join("").trimEnd() + COPY_SUFFIX;
}

import { z } from "zod";

// Zod compiles object parsers with `new Function` and tries whether it may when
// the first object schema is made. The server's Content Security Policy blocks
// that and the browser reports each attempt, so turn it off. Import `z` from
// here, not from "zod": the setting has to be in place before any schema is.
z.config({ jitless: true });

export { z };

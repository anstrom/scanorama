import js from '@eslint/js'
import globals from 'globals'
import reactHooks from 'eslint-plugin-react-hooks'
import reactRefresh from 'eslint-plugin-react-refresh'
import tseslint from 'typescript-eslint'
import { defineConfig, globalIgnores } from 'eslint/config'

export default defineConfig([
  globalIgnores(['dist', 'src/api/generated.ts']),
  {
    files: ['**/*.{ts,tsx}'],
    extends: [
      js.configs.recommended,
      tseslint.configs.recommended,
      reactHooks.configs.flat.recommended,
      reactRefresh.configs.vite,
    ],
    languageOptions: {
      ecmaVersion: 2020,
      globals: globals.browser,
    },
  },
  {
    // Keep source files small enough to read: split a page into a folder of
    // sections (see src/routes/hosts/) before it reaches the limit.
    files: ['src/**/*.{ts,tsx}'],
    ignores: ['src/api/types.ts', 'src/**/*.test.{ts,tsx}'],
    rules: {
      'max-lines': ['error', { max: 1000, skipBlankLines: true, skipComments: true }],
    },
  },
  {
    // src/lib/zod.ts turns off code generation, which the CSP blocks.
    files: ['src/**/*.{ts,tsx}'],
    ignores: ['src/lib/zod.ts'],
    rules: {
      'no-restricted-imports': ['error', {
        paths: [{ name: 'zod', message: 'Import z from src/lib/zod instead.' }],
        patterns: [{ group: ['zod/*'], message: 'Import z from src/lib/zod instead.' }],
      }],
    },
  },
])

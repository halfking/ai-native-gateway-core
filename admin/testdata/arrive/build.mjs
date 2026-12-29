import { build } from 'vite'
import vue from '@vitejs/plugin-vue'
import { resolve } from 'node:path'

await build({
  configFile: false,
  root: import.meta.dirname,
  plugins: [vue()],
  resolve: {
    dedupe: ['vue', 'vue-i18n'],
    alias: { '@web': resolve('web/src') },
  },
  build: { minify: false },
})

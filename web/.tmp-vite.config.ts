import base from './vite.config'
import { mergeConfig } from 'vite'
export default mergeConfig(base, { server: { proxy: { '/api': { target: 'http://127.0.0.1:18090', ws: true, changeOrigin: false } } } })

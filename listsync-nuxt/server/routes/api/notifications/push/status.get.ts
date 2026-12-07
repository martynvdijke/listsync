import { defineEventHandler } from 'h3'
import { proxyPush } from '../../../../utils/pushProxy'

export default defineEventHandler((event) => proxyPush(event, '/api/notifications/push/status', 'GET'))

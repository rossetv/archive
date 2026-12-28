// What the tiles and panels of Settings read. What is saved with a version is kept by save.js as it is read, so read it
// here and nowhere else. Asked for by several at once, a list is read once.
import { api } from '../api.js';
import { read } from './save.js';

export const mail = () => read('mail');
export const confirmations = () => read('confirmations');
export const signin = () => read('signin');
export const proxies = () => read('proxies');
export const ai = () => read('ai');
export const rules = () => read('rules');
export const collections = () => read('collections');
export const collectionRules = () => read('collection-rules');
export const users = () => read('users');
export const groups = () => read('groups');
export const attributes = () => read('attributes');

export const invites = () => api.get('/api/invites');
export const health = () => api.get('/api/health');
// The last letter that came by email and this person may see, and whether a newer one is still being read.
export const letter = () => api.get('/api/settings/letter');
// By an attribute's key, the value of it on the newest document that has one.
export const examples = () => api.get('/api/attributes/examples').then((r) => r.examples);
export const connector = () => api.get('/api/connector');
export const myClaude = () => api.get('/api/me/claude');
export const sessions = () => api.get('/api/sessions');
export const passkeys = () => api.get('/api/passkeys');
export const log = (query = '') => api.get(`/api/security-log${query && `?${query}`}`);
export const runs = () => api.get('/api/reprocess').then((r) => r.runs);

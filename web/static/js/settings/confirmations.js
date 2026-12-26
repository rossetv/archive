import { head } from './ui.js';

export async function confirmations(c) {
  c.append(head('Confirmation emails', 'Archive tells you what became of a message sent to the email inbox. It writes to the Archive user the documents are filed as, never to the sender.'));
}

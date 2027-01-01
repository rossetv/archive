# Documents by email

Send or forward a document to an address of its own and Archive files it. Archive can also email you once it is filed.

![An email arrives. At Amazon SES, Amazon checks it for viruses; for a mailbox (IMAP), Archive has no such check. An email with a virus is refused: nothing is filed, nor held for an admin, it is deleted at Amazon and listed in Settings, Email, and an email tells the Archive user which files and why, if you switch that on and the sender is confirmed and on your list. If Amazon could not tell, it is held. With no virus, if your mail provider or Amazon SES confirms the sender, and the sender is on your list, it is filed, and an email tells the Archive user it is filed as, if you switch that on. If not, it is held under Activity for up to 30 days, where an admin files it (this email, or the sender from now on) or discards it. Mail an admin files gives no email.](images/email.svg)

Archive takes email in one of two ways, chosen in **Settings, Email** (**Set it up**, or **Change** once it is):

- [Mailbox (IMAP)](#mailbox-imap): an ordinary mailbox, such as iCloud, Gmail or Fastmail. The quickest to set up.
- [Amazon SES](#amazon-ses): an address at your own domain, received by your own AWS account. You need both.

It uses one at a time. If you change, the other's settings and password are kept. Mail not yet collected stays where it is, in the bucket for no more than 30 days, and is collected if you change back.

Whichever you choose, list the senders you trust under **Who can send things in?**, each with the Archive user their documents are filed as. `*@example.com` allows everyone at a domain.

Archive files 50 files from one message, and reads 200 attachments at most. What it leaves out has to be sent in another message. The same panel lists such emails from the past week (to those who see every collection), and the confirmation email says so too, and where the original is: Archive does not delete it.

A locked PDF waits for its password to be typed [in Archive](documents.md#locked-pdfs), unless the person it is filed as has a remembered password that opens it. Archive tries remembered passwords only when it is sure who sent the email: **Turn away forged senders** has to be on, the sender has to pass that check, and the inbox has to be with Amazon SES, iCloud, Gmail, Fastmail or [another provider whose server you named](#mailbox-imap).

## Mailbox (IMAP)

In **Settings, Email**, set up the mailbox and choose **An ordinary mailbox**. Under **Who runs it?** pick iCloud, Gmail or Fastmail, or **Another** and enter **Its incoming (IMAP) server**. Enter the **Email address or login** and the **App password**, made in your mail account's security settings (Gmail offers one only once 2-Step Verification is on). In **Addresses it accepts**, put the address people send documents to.

With **Another**, emailed locked PDFs open by themselves only once **Mail server whose sender check counts** is filled in, under **Rarely needed**. Open two or three emails from different senders in that mailbox, show their full headers, and in each find the topmost `Authentication-Results:` line with `dmarc`, `dkim` or `spf` in it. Copy the name that follows it, such as `mx.example.com`. Where the names differ, such as `mx1.example.com` and `mx2.example.com`, fill in only the part they share, `example.com`. Fill the field in only when every email has that line, with your provider's name; otherwise leave it empty and type the passwords in Archive. The name counts for email that comes in from then on, and while **Turn away forged senders** is on, email without a check by that server is held.

Press **Test and save**. Outlook.com and Microsoft 365 do not work: they need a sign-in Archive does not support.

## Amazon SES

Amazon saves each message in a private bucket in your AWS account, and Archive collects it from there. You need no mailbox and no mail server. Amazon takes only mail that is sent to it over an encrypted connection, as almost every provider does; the rest goes back to its sender.

1. In **Settings, Email**, set up the mailbox and choose **Amazon SES, at my own domain**, then **Download the template** under **Set up the inbox in AWS, in seven steps** (it is also [here](../web/static/archive-inbox.yaml)). It makes a private bucket for the messages, a mail rule that saves them there, and a user that can reach nothing else.
2. In AWS, pick a region [where Amazon SES can receive mail](https://docs.aws.amazon.com/general/latest/gr/ses.html#ses_inbound_endpoints), such as Ireland: not all can. Open CloudFormation, choose **Create stack** and upload the template. Before you create it, tick that it may create IAM resources.

   For **Address**, give the one people will send documents to, such as `docs@inbox.example.com`. Use a new subdomain, so that the mail you have at `example.com` is not touched. The stack fails if Amazon SES in this region already has the domain of that address (here `inbox.example.com`). Leave **ExistingRuleSet** empty: only if Amazon SES already receives mail for you, give the name of its active rule set.
3. When the stack is ready, open its **Outputs**. Add **Dns1** to **Dns4** as records where you manage your domain. **Dns1** brings all mail sent to that domain to Amazon, the others prove the domain is yours. AWS often sees them within minutes, but it can take a few hours.
4. Open Amazon SES, then **Email receiving**, and set the rule set named after your stack as active. Skip this if you filled in **ExistingRuleSet**.
5. Open IAM, then **Users**, and choose the user named in the Outputs. Under **Security credentials**, create an access key. AWS shows the secret access key only once, so keep that page open until you have entered it.
6. In Archive, with **Amazon SES, at my own domain** still chosen (choose it again if you left the page), fill in the fields: **AWS region**, **Bucket** and **Folder in the bucket** from the Outputs, **Access key ID** and **Secret access key** from step 5, and the address from step 2 under **Addresses it accepts**. Then press **Test and save**.
7. Try it: send a PDF to your new address from one listed under **Who can send things in?**, wait a minute and press **Check now**.

Archive deletes a message from the bucket once it has held it, dealt with a listed sender's attachments, or refused it for a [virus](#viruses). Those it could not file, such as a Word file or a damaged PDF, are deleted too, so the sender has to send them again in a form Archive can file. Anything it leaves, such as mail for another address, mail too large or unreadable, mail with more in it than Archive files from one message, mail that Archive stopped twice while reading, or mail there is no room to hold, stays there, as does mail it never collected. The bucket deletes it after 30 days. Messages over about 30 MB may not get through at all, because of Amazon's limit.

## What is held

A message is held, and nothing is filed, when:

- its sender is not under **Who can send things in?**, or that sender's Archive user is disabled or may not add documents;
- your mail provider, or Amazon, does not confirm who sent it (SPF, DKIM or DMARC), or the lines of its header end in different ways, so that this cannot be relied on. **Turn away forged senders**, on the Email panel, switches this check off; do that only if your provider adds no such results. It is one setting for both kinds of inbox, so keep it on with Amazon SES and look at it when you change the kind. While it is off, a collection's **Post from** rules work only with Amazon SES, iCloud, Gmail, Fastmail or [another provider whose server you named](#mailbox-imap), which has to add its check to every email;
- it has still failed to file after a day;
- with Amazon SES, Amazon's virus check could not tell whether it holds a [virus](#viruses).

Held mail waits in **Activity**, as envelopes, for up to 30 days, where an admin files it once, allows the sender or discards it. A message with more than 50 files stays there after the first 50 are filed: file it once more for the next 50.

Held mail takes at most 200 messages and 500 MB. The senders of one domain, its subdomains counted with it, get 40 messages and 100 MB of that, unless the sender is on your list and passes the sender check. What does not fit is not held.

Press an envelope, or **File…** for the one on top, to open the email. Choose whom to **File as** and, under **Next time**, **Only this email** or **This sender from now on**; a message that may be forged offers no way to allow its sender. **Discard** throws it away.

## Viruses

Amazon SES scans each message for viruses (a mailbox leaves that to your provider). Archive takes nothing of a message with a virus, neither filing nor holding it, whoever sent it, and deletes it from the bucket. The list of emails left out says so, and a listed sender's Archive user is told by the [confirmation email](#confirmation-emails), if those are on. No email is sent where the sender check fails, or for an automatic reply or a bounce. Where Amazon could not tell, the message is held for you to decide, also from a listed sender. A message with a virus that was held before Archive checked for one can only be discarded.

## Confirmation emails

One email for each message, once all its documents are read: what was filed, with links, and what could not be and why. It also says so when an allowed sender's message held nothing Archive can file. A file that is [already there](documents.md#add) is listed as such, as is a scan Archive dropped in favour of [another](documents.md#two-scans-of-one-paper) that you may see. A [locked PDF](documents.md#locked-pdfs) is listed as waiting for its password, with a link to its paper. A second scan that waits for you to [choose which to keep](documents.md#two-scans-of-one-paper) is listed by its file name, and the email does not mention the question. It goes to the account address of the Archive user the sender files as, not to the sender's address.

Set the **Public address** under **Settings, Sign-in** first ([why HTTPS](running.md#https)): the emails link to it. Then open **Settings, Email** and turn on **Email us once it's filed**. The first time, it asks how they are sent: fill in your own email provider's details. It need not be the provider your inbox is with.

| Field | |
|---|---|
| They come from | an address your provider lets you send as, and not one the inbox accepts |
| Server | the outgoing (SMTP) server, such as `smtp.gmail.com` or `smtp.fastmail.com` |
| Login | usually your full email address |
| App password | Gmail, iCloud and Fastmail want one, not your own password |
| Security, Port | what your provider says, usually TLS; the port follows |

**Send me a test and save** writes to you with what is on the page, and saves it. The titles of your documents and the names of files pass through this provider and the recipient's mail.

### Sending with Amazon SES

1. In AWS, open Amazon SES, then **SMTP settings**, and choose **Create SMTP credentials**. The user name and password it shows are **Login** and **App password**. They are not the access key of your inbox.
2. Copy the SMTP endpoint from the same page into **Server**.
3. New AWS accounts can only send to addresses they have verified. Under **Identities**, add the address of everyone who is to get these emails, or ask AWS for production access.

The address in **They come from** must be verified in the same region too. Any address at the inbox's domain is, once AWS has seen the inbox's DNS records.

No email is sent for held mail, also when an admin files it later, for an automatic reply or a bounce, for a confirmation sent back to the inbox with nothing new to file (as a mail rule that forwards everything would), to an account address that the inbox accepts, or to a disabled user. Mail dealt with while confirmations were off gets none later. If sending fails, Archive tries again for about a day, shows the problem in Settings and then gives that email up. One handed to your provider that gets no answer back counts as sent, and is not tried again. Your documents are filed either way.

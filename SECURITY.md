# Security

**Found a vulnerability?** [Report it privately](https://github.com/rossetv/archive/security/advisories/new), never in a public issue or pull request. Say what it allows, how to reproduce it, and which image you ran (`sha-<commit>`).

We aim to answer within five working days and to agree a fix and a disclosure date with you.

Only the latest image, `ghcr.io/rossetv/archive:latest`, is supported. Fixes land on `main`, which publishes it.

## Known limit

Someone allowed to add or rename a value of an attribute (a sender, a tag, any name in a list), or to give a document an account by its ID, can find out whether a name or ID they guess already exists, even on documents they cannot see. They cannot find out where it is used.

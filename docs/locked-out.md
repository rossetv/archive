# Locked out

![If nobody finished the first setup, restart Archive and its log shows a new setup link. If any admin can sign in, ask them for a recovery link. If not, run the recover command on the server and open the link it prints.](images/locked-out.svg)

## The recover command

```sh
docker exec archive /archive recover
```

It prints a one-time admin link that works for one hour. It fixes a lost passkey, a lost authenticator, a forgotten password and a wrong gateway setting.

## Your address changed

Passkeys work only at the hostname they were made on. After a move:

1. Get a link for the new address:

   ```sh
   docker exec archive /archive recover --base https://new.example.com
   ```

2. Open it, choose **Sign-in** in the account menu, press **Move** beside the old address, enter the new one and press **Try it and move**.
3. Add a new passkey under **You**, also in the account menu.
4. Send a recovery link to anyone else who had only a passkey: **Settings, People**, the person, **Help them back in**.

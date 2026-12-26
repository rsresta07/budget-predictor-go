# Putting Masanta online for free

Three free services, no paid plan:

| Part | Service | What the free plan gives |
|---|---|---|
| Database | [Neon](https://neon.com/docs/introduction/plans) | 1 GB of Postgres, does not expire |
| API (Go) | [Render](https://render.com/docs/free) | One web service, 750 hours a month |
| Website (Next.js) | [Vercel Hobby](https://vercel.com/docs/plans/hobby) | Personal, non-commercial use |

Good to know before you start:

- The API falls asleep after 15 minutes without visitors. The next visit waits up to a minute; the sign-in page says so.
- Render's own free Postgres is deleted after 30 days. That is why the database is on Neon.
- Render's free disk is wiped at every restart, so automatic backups do not last there. Download a full backup now and then: Settings → Data → Full backup.
- Free plans change. Check the linked pages if something looks different. A service may ask for a card to verify you.

---

## 1. Google sign-in

Do this first; it also makes `http://localhost:3000` work.

1. Open <https://console.cloud.google.com/apis/credentials> and pick or create a project.
2. If asked, fill in the consent screen: type **External**, app name, your email. No extra scopes.
3. **Create credentials → OAuth client ID → Web application**, or open the client you already have.
4. Under **Authorized JavaScript origins** add both:
   - `http://localhost:3000`
   - `http://localhost`
5. Leave **Authorized redirect URIs** empty. Save. Google can take a few minutes to apply it.
6. Put the **Client ID** in `.env` as `GOOGLE_CLIENT_ID=` and restart the API.

The client secret is not used. Do not put it anywhere.

"The given origin is not allowed" or a 403 from Google means step 4 is missing or the address differs (`127.0.0.1` is not `localhost`).

While the consent screen is in **Testing**, only the test users you list can sign in. Press **Publish app** to let anyone in.

## 2. Database (Neon)

1. Sign up at <https://neon.com> and create a project. Choose Singapore, the closest to Nepal, and use the same region for the API.
2. Open **Connect**, turn **Connection pooling** off, and note host, user, password and database name.

There is nothing to run: the API creates the tables when it starts.

## 3. API (Render)

1. Push `masanta-api` to GitHub.
2. In <https://dashboard.render.com> choose **New → Blueprint** and pick the repository. `render.yaml` fills in the rest.
3. Render asks for these values:

   | Name | Value |
   |---|---|
   | `DB_HOST`, `DB_USER`, `DB_PASSWORD`, `DB_NAME` | From Neon |
   | `GOOGLE_CLIENT_ID` | From step 1 |

   `JWT_SECRET` is made for you. Do not set `PORT`; Render does.
4. When it is live, open `https://<your-api>.onrender.com/health`. It should answer.

## 4. Website (Vercel)

1. Push `masanta-ui` to GitHub.
2. In <https://vercel.com/new> import the repository.
3. Before deploying, add one environment variable: `API_ORIGIN` = `https://<your-api>.onrender.com`
4. Deploy. If you change `API_ORIGIN` later, deploy again; it is read while building.

## 5. Allow the new address in Google

Back in step 1's client, add `https://<your-site>.vercel.app` to **Authorized JavaScript origins**.

Open the site on your phone, sign in, and press **Install** on Home or in Settings to use it like an app.

## 6. Notifications (optional)

Without this step the app works the same and shows nothing about notifications.

1. Open <https://console.firebase.google.com> and create a project just for this app. Analytics is not needed.
2. **Project settings → General → Your apps → Web (`</>`)**: register an app and note `apiKey` and `appId`.
3. **Project settings → Cloud Messaging → Web Push certificates → Generate key pair**: note the key.
4. **Project settings → Service accounts → Generate new private key**: downloads a JSON file. It is a **secret**: keep it outside the project folders and never commit or send it.
5. Put these in `.env` and in Render under **Environment**, then restart the API:

   | Name | Value |
   |---|---|
   | `FIREBASE_WEB_API_KEY` | `apiKey` |
   | `FIREBASE_WEB_APP_ID` | `appId`, like `1:123456:web:abc` |
   | `FIREBASE_WEB_VAPID_KEY` | The key pair from step 3 |
   | `FIREBASE_SERVICE_ACCOUNT` | The JSON file as one line: `base64 -w0 key.json` |

6. The API log says `notifications are on`, or names the value that is wrong.
7. In the app: Settings → Notifications → **Turn on**, then **Send a test**. On an iPhone, install the app first and open it from the Home Screen (iOS 16.4 or newer).

**Reminders while the free API sleeps:** a sleeping server sends nothing, but it catches up the moment it wakes. Let a free timer such as <https://cron-job.org> open `https://<your-api>.onrender.com/health` twice a day, at 08:05 and 19:05 Nepal time, with the longest timeout it offers. Morning bills and evening reminders then arrive on time.

---

## Bringing your data

- **From Cashew:** in Cashew export the data file, then More → Import data → From Cashew.
- **From this app on another computer:** Settings → Data → Full backup there, then Restore a backup here.

## Running it on your computer

```sh
cd masanta-api && make configure && make dev   # http://localhost:8080
cd masanta-ui && npm install && npm run dev  # http://localhost:3000
```

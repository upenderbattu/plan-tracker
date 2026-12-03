# Plan Tracker

A phone-first web app for daily diet, macros, supplements and weekly progress. No build step, no server, no accounts. Everything you log stays in your own browser (localStorage); the code contains none of your health data.

## What it does

- **Today:** one-tap meal logging from the plan's menu (with protein swaps), quick-add for anything else, running calories / protein / carbs / fat / saturated fat / fiber / water against your targets, supplement checklist, weight, waist and training.
- **Progress:** weight chart with a 7-day average and goal line, the weekly adjustment rule (cut or add 150 kcal), a 7-day adherence table and a 14-day log.
- **Settings:** edit targets, export / import a JSON backup.

## Hosting

Netlify serves the `site/` folder. Every push to `main` runs `.github/workflows/deploy.yml`, which deploys `site/` to https://plan-tracker-upen.netlify.app with the Netlify CLI. It needs one repository secret, `NETLIFY_AUTH_TOKEN` (a Netlify personal access token). You can also run it by hand from the Actions tab.

Install on your phone: iPhone Safari → Share → Add to Home Screen. Android Chrome → menu → Install app.

## Things to know

- Data lives per device and per web address. Use the same URL every time, and export a backup every couple of weeks (Settings → Export backup). Clearing browser data erases it.
- To ship a change, edit `index.html` and bump `CACHE` in `sw.js` (for example `plan-tracker-v2`) so phones pick up the new version.
- Nutrition values are estimates taken from the plan's menu. Edit the `F` table at the top of the script in `index.html` to change a food or its portion.
- Not medical advice.

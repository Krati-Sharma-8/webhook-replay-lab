import { test, expect } from "@playwright/test";
import type { Snapshot } from "../src/types";

test("recover a failed order and resume the persisted shipping label", async ({
  page,
}) => {
  const started = Date.now();
  await page.goto("/");
  await page.getByRole("button", { name: "Run failure demo" }).click();
  await expect(page.getByText("HTTP 503", { exact: true })).toHaveCount(3, {
    timeout: 30_000,
  });
  await page.getByRole("button", { name: "Restore shipping app" }).click();
  await page.getByRole("button", { name: "Replay event" }).click();
  const label = page.getByTestId("label-id");
  await expect(label).toBeVisible({ timeout: 10_000 });
  const id = await label.innerText();
  const elapsed = Date.now() - started;
  expect(elapsed).toBeLessThan(60_000);
  await page.reload();
  await expect(label).toHaveText(id);
  await expect(page.getByText("Manual replay", { exact: true })).toBeVisible();
  await expect(page.getByText("HTTP 503", { exact: true })).toHaveCount(3);
  const response = await page.request.get("/api/state");
  expect(response.ok()).toBeTruthy();
  const state: Snapshot = await response.json();
  expect(state.labels.map((l) => l.id)).toEqual([id]);
  expect(state.deliveries[1].parent).toEqual(state.deliveries[0].id);
  expect(state.labels[0].delivery_id).toEqual(state.deliveries[1].id);
  // Save the actual successful run for the reviewer documentation on demand.
  if (process.env.SCREENSHOT_PATH) {
    await page.getByRole("button", { name: "Response", exact: true }).click();
    await page.screenshot({
      path: process.env.SCREENSHOT_PATH,
      fullPage: true,
    });
  }
  console.log(
    `Failure-to-label browser flow: ${elapsed} ms; persisted label ${id}`,
  );
});

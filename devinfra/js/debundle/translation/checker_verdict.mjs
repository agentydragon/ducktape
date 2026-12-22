const checkerVerdicts = new Map([
  [0, { name: "accept", output: /^PLAN SOUND$/m }],
  [1, { name: "reject", output: /^(TRANSLATION REJECT|PLAN NOT SOUND):/m }],
  [4, { name: "obligations", output: /^OBLIGATIONS:/m }],
]);

// A crash, usage error or malformed report is never a checker rejection.
export function checkerVerdict({ status, stdout, stderr, error, signal }) {
  if (error) throw error;
  if (signal) throw new Error(`translate terminated by ${signal}`);
  const outcome = checkerVerdicts.get(status);
  const markers = [...checkerVerdicts.values()];
  const reports = stdout.split("\n").filter((line) => markers.some(({ output }) => output.test(line)));
  if (stderr.trim() || reports.length !== 1 || !outcome?.output.test(reports[0]))
    throw new Error(`unexpected translate exit ${status}\n${stdout}${stderr}`);
  return outcome.name;
}

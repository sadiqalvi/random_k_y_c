// Private client orchestration. Never forward this model or errors to a partner.
(function (root) {
  'use strict';
  root.PyPSXKycRegistration = async function (
    command,
    read,
    { delay = (ms) => new Promise((r) => setTimeout(r, ms)), now = Date.now, timeout = 90000 } = {},
  ) {
    // Observed local page-63 work took 15s; queue acceptance cannot mean OTP dispatch.
    // Poll durable completion for up to 90s, without automatically retrying a failed
    // write or resending codes. The user can refresh safely after this UI deadline.
    const deadline = now() + timeout;
    for (let dispatch = 0; dispatch < 3 && now() < deadline; dispatch++) {
      const before = await read();
      if (before.application?.current_page === 'signup:awaiting_otp') return { complete: true };
      const response = await command(),
        body = response.private || response;
      // state: a fixed reason the controller passes on as the command's state (H31, 2026-11-18).
      if (response.complete === false)
        throw Object.assign(
          Error(
            body.detail ||
              body.error?.message ||
              'CDC registration could not continue. Check the secure progress details.',
          ),
          { code: response.state || body.state || '' },
        );
      const jobID = body.job_id;
      if (!jobID) {
        if (body.next === 'codes') return { complete: true };
        throw Error(body.detail || 'Refresh your registration progress before continuing.');
      }
      while (now() < deadline) {
        const state = await read(),
          job = (state.jobs || []).find((j) => j.job_id === jobID);
        // CDC already has an account for this CNIC ("User Already Exist"): registration was
        // stopped and sign-in is next; said as already_registered, not a generic refusal (H31).
        if (job?.status === 'FAILED' || job?.status === 'SUPERSEDED')
          throw Object.assign(
            Error(
              job.error || job.result?.detail || 'CDC could not complete this registration step. Review your details.',
            ),
            { code: job.result?.next === 'existing_account' ? 'already_registered' : '' },
          );
        if (job?.status === 'COMPLETED') {
          if (state.application?.current_page === 'signup:awaiting_otp') return { complete: true };
          // A previously running public warm/identity job can be returned by the
          // server's existing active-job fence. Wait for it, then request continuation.
          break;
        }
        await delay(1000);
      }
    }
    throw Error(
      'CDC is still processing your registration. Refresh progress before trying again; do not request new codes yet.',
    );
  };
})(globalThis);

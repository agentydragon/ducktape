// Test harness for a synthetic relying party and viewer.
const fixture = {
  async register() {
    const key = await navigator.credentials.create({
      publicKey: {
        challenge: crypto.getRandomValues(new Uint8Array(32)),
        rp: { id: location.hostname, name: "Test shop" },
        user: { id: new Uint8Array([1]), name: "owner", displayName: "Owner" },
        pubKeyCredParams: [{ type: "public-key", alg: -7 }],
        timeout: 10000,
      },
    });
    return key.toJSON();
  },

  async untrusted(id) {
    const publicKey = PublicKeyCredential.parseRequestOptionsFromJSON({
      rpId: "localhost",
      challenge: id,
      allowCredentials: [{ type: "public-key", id }],
      extensions: { remoteDesktopClientOverride: { origin: "http://localhost", sameOriginWithAncestors: true } },
    });
    return navigator.credentials.get({ publicKey }).then(
      () => "signed",
      (error) => error.name
    );
  },

  start({ challenge, id }) {
    this.controller = new AbortController();
    const publicKey = PublicKeyCredential.parseRequestOptionsFromJSON({
      rpId: location.hostname,
      challenge,
      allowCredentials: [{ type: "public-key", id }],
      timeout: 12000,
    });
    this.result = navigator.credentials.get({ publicKey, signal: this.controller.signal }).then(
      (key) => key.toJSON(),
      (error) => error.name
    );
  },
};

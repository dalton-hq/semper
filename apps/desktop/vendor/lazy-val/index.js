"use strict";
// A promise made on first use, then kept (DECISIONS 406). electron-updater
// asks for new Lazy(create), .value (get and set) and .hasValue.
class Lazy {
  #create;
  #kept;
  constructor(create) {
    this.#create = create;
  }
  get hasValue() {
    return this.#create === null;
  }
  get value() {
    if (this.#create !== null) this.value = this.#create();
    return this.#kept;
  }
  set value(promise) {
    this.#kept = promise;
    this.#create = null;
  }
}
exports.Lazy = Lazy;

// Every failure surfaces as an ApiError: codes come from the engine
// (engine/errors.go) or from the transport itself.

export class ApiError extends Error {
  code: string;
  constructor(code: string, message: string) {
    super(message);
    this.name = "ApiError";
    this.code = code;
  }
}

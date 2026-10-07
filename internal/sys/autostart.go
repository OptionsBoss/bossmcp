package sys

import "errors"

// ErrTemporaryBinary means the running executable lives in a temporary
// directory (`go run`, a test binary): an autostart entry pointing at it
// would break as soon as that file is cleaned up, so none is written.
var ErrTemporaryBinary = errors.New("sys: refusing to autostart a binary in a temporary directory")

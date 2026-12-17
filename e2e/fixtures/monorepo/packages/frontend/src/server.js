const { greet } = require('./greeting.js');

exports.respond = path => {
  switch (path) {
    case '/': return { status: 200, body: greet() };
    case '/health': return { status: 200, body: 'ok' };
    default: return { status: 404, body: 'not found' };
  }
};

#!/usr/bin/env node
'use strict';
const path = require('path');
const { runChild } = require('./child');
runChild(process.execPath, [path.join(__dirname, 'fabric.js'), 'connect', ...process.argv.slice(2)]);

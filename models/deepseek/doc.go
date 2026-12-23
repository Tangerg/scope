// Package deepseek calls the chat API of DeepSeek.
//
// The reasoning effort none turns thinking off; without an effort DeepSeek
// thinks with the effort high. While it thinks, a temperature and a required or
// named tool choice are errors. [ModelFlash] takes top_p only while it thinks,
// and [ModelV4Pro] only while it does not. For any other model top_p is an
// error.
package deepseek

/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package middleware

import "github.com/gin-gonic/gin"

// SecurityHeaders sets the headers that must be present even when a request
// reaches the process directly, before Nginx. HSTS stays on the TLS proxy.
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		switch c.Request.URL.Path {
		case "/user/reset", "/user/reset/", "/reset", "/reset/":
			c.Header("Referrer-Policy", "no-referrer")
		}
		c.Header("Content-Security-Policy", "frame-ancestors 'none'")
		// Home handlers overwrite this when the page is allowed to be indexed.
		c.Header("X-Robots-Tag", "noindex")
		c.Next()
	}
}
